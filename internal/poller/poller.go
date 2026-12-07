// Package poller runs one poll cycle: discover PRs, fetch snapshots, diff,
// persist, then deliver actions. Only the daemon runs real cycles (so events are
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
	SearchPRs(ctx context.Context, query string) ([]string, error)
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
}

type delivery struct {
	event  diff.Event
	snap   github.Snapshot
	paneID string
}

// Cycle runs one poll cycle. With dryRun nothing is written and no action runs:
// the Result lists what would have happened.
func (p *Poller) Cycle(ctx context.Context, dryRun bool) (*Result, error) {
	res := &Result{At: time.Now(), DryRun: dryRun, Events: []diff.Event{}, Actions: []rules.Action{}}

	discovered := map[string]bool{}
	if p.Cfg.Discover {
		for _, q := range p.Cfg.Queries {
			keys, err := p.GH.SearchPRs(ctx, q)
			if err != nil {
				res.addErr(p.Log, "search %q: %v", q, err)
				continue
			}
			for _, k := range keys {
				discovered[k] = true
			}
		}
	}

	if !dryRun {
		if err := p.unlinkDeadPanes(ctx); err != nil {
			return nil, err
		}
	}

	// Network calls happen outside the state lock so track/untrack never wait on GitHub.
	current, err := p.Store.Read()
	if err != nil {
		return nil, err
	}
	keys := map[string]bool{}
	for k := range current.PRs {
		keys[k] = true
	}
	for k := range discovered {
		keys[k] = true
	}
	snapshots := map[string]*github.Snapshot{}
	for _, k := range sortedKeys(keys) {
		snap, err := p.GH.FetchPR(ctx, k)
		if err != nil {
			res.addErr(p.Log, "fetch %s: %v", k, err)
			continue
		}
		snapshots[k] = snap // nil = gone / no access
	}

	var deliveries []delivery
	var titles [][2]string // pane, title
	apply := func(st *state.State) error {
		deliveries, titles = p.apply(st, discovered, snapshots)
		res.Tracked = len(st.PRs)
		return nil
	}
	if dryRun {
		_ = apply(current) // mutate the copy we read; never saved
	} else if err := p.Store.Update(apply); err != nil {
		return nil, err
	}

	if !dryRun {
		for _, t := range titles {
			if err := p.Herdr.SetPaneTitle(ctx, t[0], t[1]); err != nil {
				p.Log.Warn("set pane title", "pane", t[0], "err", err)
			}
		}
	}
	for _, d := range deliveries {
		res.Events = append(res.Events, d.event)
		for _, a := range rules.Plan(p.Cfg, d.event, d.snap, d.paneID) {
			if !dryRun {
				p.Log.Info("event", "kind", d.event.Kind, "pr", d.event.Key, "pane", d.paneID, "action", a.Kind)
				p.Exec.Execute(ctx, &a, d.snap)
			}
			res.Actions = append(res.Actions, a)
		}
	}
	return res, nil
}

// apply diffs every fetched snapshot against the stored one and updates st.
func (p *Poller) apply(st *state.State, discovered map[string]bool, snapshots map[string]*github.Snapshot) ([]delivery, [][2]string) {
	for k := range discovered {
		if _, ok := st.PRs[k]; !ok {
			st.PRs[k] = &state.Entry{Source: state.SourceDiscovered}
		}
	}
	var deliveries []delivery
	var titles [][2]string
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
			deliveries = append(deliveries, delivery{ev, *snap, entry.PaneID})
		}
		if entry.PaneID != "" {
			if line := diff.StatusLine(*snap); line != entry.PaneTitle {
				titles = append(titles, [2]string{entry.PaneID, line})
				entry.PaneTitle = line
			}
		}
		entry.Snapshot = snap
		finished := snap.State != "OPEN"
		stale := entry.Source == state.SourceDiscovered && entry.PaneID == "" && p.Cfg.Discover && !discovered[key]
		if finished || stale {
			delete(st.PRs, key)
		}
	}
	return deliveries, titles
}

// unlinkDeadPanes keeps tracking PRs whose pane is gone, but notify-only.
func (p *Poller) unlinkDeadPanes(ctx context.Context) error {
	st, err := p.Store.Read()
	if err != nil {
		return err
	}
	dead := map[string]bool{}
	for k, e := range st.PRs {
		if e.PaneID != "" && !p.Herdr.PaneExists(ctx, e.PaneID) {
			dead[k] = true
		}
	}
	if len(dead) == 0 {
		return nil
	}
	return p.Store.Update(func(st *state.State) error {
		for k := range dead {
			if e, ok := st.PRs[k]; ok {
				p.Log.Info("pane is gone; unlinking", "pane", e.PaneID, "pr", k)
				e.PaneID, e.PaneTitle = "", ""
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
