// Package poller runs one poll cycle over the tracked PRs: fetch snapshots, diff,
// persist, deliver actions. Only the daemon runs real cycles (so events are
// processed in one place); `poll --dry-run` runs a read-only cycle.
package poller

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"time"

	"github.com/sbouchardet/pr-herdr/internal/config"
	"github.com/sbouchardet/pr-herdr/internal/diff"
	"github.com/sbouchardet/pr-herdr/internal/github"
	"github.com/sbouchardet/pr-herdr/internal/herdr"
	"github.com/sbouchardet/pr-herdr/internal/rules"
	"github.com/sbouchardet/pr-herdr/internal/state"
)

// GitHub is what the poller needs from GitHub. *github.Client implements it.
type GitHub interface {
	FetchPR(ctx context.Context, key string) (*github.Snapshot, error)
}

// Result describes one cycle.
type Result struct {
	At      time.Time      `json:"at"`
	DryRun  bool           `json:"dry_run,omitempty"`
	Tracked int            `json:"tracked"`
	Events  []diff.Event   `json:"events"`
	Actions []rules.Action `json:"actions"`
	Errors  []string       `json:"errors,omitempty"`
}

// Poller holds a cycle's dependencies.
type Poller struct {
	Cfg   *config.Config
	GH    GitHub
	Herdr herdr.Client
	Exec  *rules.Executor
	Store state.Store
	Log   *slog.Logger
	// RefreshAll makes the cycle report every tracked pane's title and
	// tokens, not only the changed ones: herdr forgets tokens when its server
	// restarts, and the daemon starts with it.
	RefreshAll bool
}

type delivery struct {
	event   diff.Event
	snap    github.Snapshot
	paneID  string
	session string
}

type title struct {
	key, session, pane, text string
	tokens                   map[string]string
	dropped                  bool
}

// Cycle runs one poll cycle. With dryRun nothing is written and no action runs:
// the Result lists what would have happened.
func (p *Poller) Cycle(ctx context.Context, dryRun bool) (*Result, error) {
	res := &Result{At: time.Now(), DryRun: dryRun, Events: []diff.Event{}, Actions: []rules.Action{}}

	if !dryRun {
		if err := p.untrackPaneless(ctx); err != nil {
			return nil, err
		}
	}

	// Network calls happen outside the state lock so track/untrack never wait on GitHub.
	current, err := p.Store.Read()
	if err != nil {
		return nil, err
	}
	snapshots := map[string]*github.Snapshot{}
	for _, k := range sortedKeys(current.PRs) {
		snap, err := p.GH.FetchPR(ctx, k)
		if err != nil {
			res.addErr(p.Log, "fetch %s: %v", k, err)
			continue
		}
		snapshots[k] = snap // nil = gone / no access
	}

	var deliveries []delivery
	var titles []title
	apply := func(st *state.State) error {
		deliveries, titles = p.apply(st, snapshots)
		res.Tracked = len(st.PRs)
		return nil
	}
	if dryRun {
		_ = apply(current) // mutate the copy we read; never saved
	} else if err := p.Store.Update(apply); err != nil {
		return nil, err
	}

	if !dryRun {
		p.pushTitles(ctx, titles)
	}
	p.deliver(ctx, res, deliveries, dryRun)
	return res, nil
}

// deliver plans each event's actions and, unless dryRun, performs them.
func (p *Poller) deliver(ctx context.Context, res *Result, deliveries []delivery, dryRun bool) {
	for _, d := range deliveries {
		res.Events = append(res.Events, d.event)
		for _, a := range rules.Plan(p.Cfg, d.event, d.snap, d.paneID, d.session) {
			if !dryRun {
				p.Log.Info("event", "kind", d.event.Kind, "pr", d.event.Key, "pane", d.paneID, "action", a.Kind)
				p.Exec.Execute(ctx, &a, d.snap)
			}
			res.Actions = append(res.Actions, a)
		}
	}
}

// apply diffs every fetched snapshot against the stored one and updates st.
func (p *Poller) apply(st *state.State, snapshots map[string]*github.Snapshot) ([]delivery, []title) {
	var deliveries []delivery
	var titles []title
	for _, key := range sortedKeys(snapshots) {
		snap := snapshots[key]
		entry, ok := st.PRs[key]
		if !ok { // untracked while we were fetching
			continue
		}
		if snap == nil {
			p.Log.Warn("PR not found or no access; dropping", "pr", key)
			delete(st.PRs, key)
			continue
		}
		for _, ev := range diff.Diff(key, entry.Snapshot, *snap) {
			deliveries = append(deliveries, delivery{ev, *snap, entry.PaneID, entry.Session})
		}
		if entry.PaneID != "" {
			if line := diff.StatusLine(*snap); line != entry.PaneTitle || p.RefreshAll {
				titles = append(titles, title{key, entry.Session, entry.PaneID, line, diff.PaneTokens(*snap), snap.State != "OPEN"})
				entry.PaneTitle = line
			}
		}
		entry.Snapshot = snap
		if snap.State != "OPEN" {
			delete(st.PRs, key)
		}
	}
	if p.RefreshAll { // PRs whose fetch failed keep their last snapshot
		for _, key := range sortedKeys(st.PRs) {
			if e := st.PRs[key]; snapshots[key] == nil && e.PaneID != "" && e.Snapshot != nil {
				titles = append(titles, title{key, e.Session, e.PaneID, diff.StatusLine(*e.Snapshot), diff.PaneTokens(*e.Snapshot), false})
			}
		}
	}
	return deliveries, titles
}

func (p *Poller) pushTitles(ctx context.Context, titles []title) {
	if len(titles) == 0 {
		return
	}
	st, err := p.Store.Read()
	if err != nil {
		p.Log.Warn("read state before reporting pane metadata", "err", err)
		return
	}
	for _, t := range titles {
		if e, ok := st.PRs[t.key]; !t.dropped && (!ok || e.PaneID != t.pane || e.Session != t.session) {
			continue
		}
		if err := p.Herdr.In(t.session).ReportMetadata(ctx, t.pane, t.text, t.tokens); err != nil {
			p.Log.Warn("report pane metadata", "session", t.session, "pane", t.pane, "err", err)
		}
	}
}

// untrackPaneless stops tracking PRs without a pane: one whose pane is gone,
// and one an older version tracked without a pane. Panes of a session that
// isn't running are left alone: they may come back with it.
func (p *Poller) untrackPaneless(ctx context.Context) error {
	st, err := p.Store.Read()
	if err != nil {
		return err
	}
	type pane struct{ session, id, why string }
	gone := map[string]pane{}
	alive := map[string]bool{}
	for k, e := range st.PRs {
		if e.PaneID == "" {
			gone[k] = pane{e.Session, "", "no pane; untracking"}
			continue
		}
		h := p.Herdr.In(e.Session)
		up, seen := alive[e.Session]
		if !seen {
			up = h.Ping(ctx) == nil
			alive[e.Session] = up
		}
		if up && !h.PaneExists(ctx, e.PaneID) {
			gone[k] = pane{e.Session, e.PaneID, "pane is gone; untracking"}
		}
	}
	if len(gone) == 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return p.Store.Update(func(st *state.State) error {
		for k, g := range gone {
			// a PR relinked since the check keeps its new pane
			if e, ok := st.PRs[k]; ok && e.PaneID == g.id && e.Session == g.session {
				p.Log.Info(g.why, "pr", k, "pane", g.id, "session", g.session)
				delete(st.PRs, k)
			}
		}
		return nil
	})
}

func (r *Result) addErr(log *slog.Logger, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	log.Warn(msg)
	r.Errors = append(r.Errors, msg)
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
