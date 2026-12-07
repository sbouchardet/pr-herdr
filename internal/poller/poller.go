// Package poller runs one poll cycle: discover PRs, fetch snapshots, diff,
// persist, deliver actions, open tabs, then announce newly discovered PRs. Only the daemon runs real cycles (so events are
// processed in one place); `poll --dry-run` runs a read-only cycle.
package poller

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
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
	Placed  []Placement    `json:"placed,omitempty"`
	Errors  []string       `json:"errors,omitempty"`
}

// Placement is a tab opened (or, in a dry run, to be opened) for a repo's PR.
type Placement struct {
	Key       string `json:"key"`
	Session   string `json:"session,omitempty"`
	Workspace string `json:"workspace"`
	Cwd       string `json:"cwd,omitempty"`
	Agent     string `json:"agent,omitempty"`
	PaneID    string `json:"pane_id,omitempty"`
	Error     string `json:"error,omitempty"`
}

// Describe is a one-line human description, used by poll output.
func (pl Placement) Describe() string {
	s := fmt.Sprintf("open tab %s in workspace %q", pl.Key, pl.Workspace)
	if pl.Session != "" {
		s += fmt.Sprintf(" of session %q", pl.Session)
	}
	if pl.PaneID != "" {
		s += " (pane " + pl.PaneID + ")"
	}
	if pl.Agent != "" {
		s += ", start " + pl.Agent
	}
	return s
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
	event   diff.Event
	snap    github.Snapshot
	paneID  string
	session string
}

type title struct{ session, pane, text string }

// Cycle runs one poll cycle. With dryRun nothing is written and no action runs:
// the Result lists what would have happened.
func (p *Poller) Cycle(ctx context.Context, dryRun bool) (*Result, error) {
	res := &Result{At: time.Now(), DryRun: dryRun, Events: []diff.Event{}, Actions: []rules.Action{}}

	discovered := map[string]string{} // key → the first search that found it
	searched := p.Cfg.Discover        // every search answered
	if p.Cfg.Discover {
		for _, q := range p.Cfg.Queries {
			keys, err := p.GH.SearchPRs(ctx, q)
			if err != nil {
				res.addErr(p.Log, "search %q: %v", q, err)
				searched = false
				continue
			}
			for _, k := range keys {
				if _, seen := discovered[k]; !seen && p.Cfg.Follows(repoOf(k)) {
					discovered[k] = q
				}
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
	var titles []title
	apply := func(st *state.State) error {
		deliveries, titles = p.apply(st, discovered, searched, snapshots)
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
			if err := p.Herdr.In(t.session).SetPaneTitle(ctx, t.pane, t.text); err != nil {
				p.Log.Warn("set pane title", "session", t.session, "pane", t.pane, "err", err)
			}
		}
	}
	p.deliver(ctx, res, deliveries, dryRun)
	if err := p.place(ctx, res, current, dryRun); err != nil {
		return nil, err
	}
	if err := p.announce(ctx, res, current, dryRun); err != nil {
		return nil, err
	}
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

// newTabPane stands, in a dry run, for the pane of a tab place would open.
const newTabPane = "(new tab)"

// announce delivers pr.discovered for PRs that a search brought in. It runs
// after place so that a prompt rule has the PR's new pane (and agent): a PR
// whose tab is still due waits for it, like the tab waits for its session.
func (p *Poller) announce(ctx context.Context, res *Result, current *state.State, dryRun bool) error {
	if !dryRun { // place may have linked panes since
		var err error
		if current, err = p.Store.Read(); err != nil {
			return err
		}
	}
	planned := map[string]bool{}
	for _, pl := range res.Placed {
		planned[pl.Key] = pl.Error == ""
	}
	var deliveries []delivery
	for _, key := range sortedKeys(current.PRs) {
		e := current.PRs[key]
		if e.Discovered == "" || e.Snapshot == nil {
			continue
		}
		d := delivery{diff.Discovered(key, *e.Snapshot, e.Discovered), *e.Snapshot, e.PaneID, e.Session}
		if proj := p.tabDue(key, e); proj != nil {
			if !dryRun || !planned[key] {
				continue
			}
			d.paneID, d.session = newTabPane, proj.HerdrSession()
		}
		deliveries = append(deliveries, d)
	}
	if len(deliveries) == 0 {
		return nil
	}
	if !dryRun { // cleared before acting, like other events are saved before delivery
		err := p.Store.Update(func(st *state.State) error {
			for _, d := range deliveries {
				if e, ok := st.PRs[d.event.Key]; ok {
					e.Discovered = ""
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	p.deliver(ctx, res, deliveries, dryRun)
	return nil
}

// tabDue returns the PR's repo when place should open a tab for it, else nil.
func (p *Poller) tabDue(key string, e *state.Entry) *config.Repo {
	if e.Placed || e.PaneID != "" || e.Snapshot == nil || e.Snapshot.State != "OPEN" {
		return nil
	}
	proj := p.Cfg.RepoFor(repoOf(key))
	if proj == nil || proj.Workspace == "" {
		return nil
	}
	return proj
}

// place opens a tab for every PR of a repo with a workspace that has no pane
// yet (the first time only: a tab the user closes is not reopened). A PR whose
// session isn't running waits, notify-only, for a later cycle.
func (p *Poller) place(ctx context.Context, res *Result, current *state.State, dryRun bool) error {
	if !dryRun { // current may be stale: the cycle just saved
		var err error
		if current, err = p.Store.Read(); err != nil {
			return err
		}
	}
	alive := map[string]bool{}
	for _, key := range sortedKeys(current.PRs) {
		e := current.PRs[key]
		proj := p.tabDue(key, e)
		if proj == nil {
			continue
		}
		session := proj.HerdrSession()
		h := p.Herdr.In(session)
		up, seen := alive[session]
		if !seen {
			up = h.Ping(ctx) == nil
			alive[session] = up
		}
		if !up {
			continue
		}
		pl := Placement{Key: key, Session: session, Workspace: proj.Workspace, Cwd: proj.Cwd, Agent: proj.Agent}
		if dryRun {
			res.Placed = append(res.Placed, pl)
			continue
		}
		pane, err := h.OpenTab(ctx, proj.Workspace, key, proj.Cwd)
		if err != nil {
			pl.Error = err.Error()
			res.Placed = append(res.Placed, pl)
			res.addErr(p.Log, "open tab for %s: %v", key, err)
			continue // retried next cycle
		}
		pl.PaneID = pane
		line := diff.StatusLine(*e.Snapshot)
		if err := h.SetPaneTitle(ctx, pane, line); err != nil {
			p.Log.Warn("set pane title", "pane", pane, "err", err)
		}
		if proj.Agent != "" {
			if err := h.StartAgent(ctx, pane, agentName(*e.Snapshot), proj.Agent); err != nil {
				pl.Error = err.Error()
				res.addErr(p.Log, "start %s for %s: %v", proj.Agent, key, err)
			}
		}
		res.Placed = append(res.Placed, pl)
		p.Log.Info("opened tab", "pr", key, "session", session, "workspace", proj.Workspace, "pane", pane)
		err = p.Store.Update(func(st *state.State) error {
			if e, ok := st.PRs[key]; ok {
				e.PaneID, e.Session, e.PaneTitle, e.Placed = pane, session, line, true
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// agentName is the name herdr shows for the PR's agent, e.g. "app-7". herdr
// requires a lowercase letter first, then [a-z0-9_-], 1–32 characters.
func agentName(s github.Snapshot) string {
	suffix := fmt.Sprintf("-%d", s.Number)
	var b strings.Builder
	for _, r := range strings.ToLower(s.Repo[strings.LastIndex(s.Repo, "/")+1:]) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteRune('-')
		}
	}
	name := b.String()
	if name == "" || name[0] < 'a' || name[0] > 'z' {
		name = "pr-" + name
	}
	return strings.TrimRight(name[:min(len(name), 32-len(suffix))], "-") + suffix
}

func repoOf(key string) string {
	repo, _, _ := strings.Cut(key, "#")
	return repo
}

// apply diffs every fetched snapshot against the stored one and updates st. A
// PR a search brings in gets a pending pr.discovered, except before the first
// cycle whose searches all answered (the baseline).
func (p *Poller) apply(st *state.State, discovered map[string]string, searched bool, snapshots map[string]*github.Snapshot) ([]delivery, []title) {
	for k, q := range discovered {
		if _, ok := st.PRs[k]; !ok {
			e := &state.Entry{Source: state.SourceDiscovered}
			if st.Baselined {
				e.Discovered = q
			}
			st.PRs[k] = e
		}
	}
	st.Baselined = st.Baselined || searched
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
			if line := diff.StatusLine(*snap); line != entry.PaneTitle {
				titles = append(titles, title{entry.Session, entry.PaneID, line})
				entry.PaneTitle = line
			}
		}
		entry.Snapshot = snap
		finished := snap.State != "OPEN"
		stale := entry.Source == state.SourceDiscovered && entry.PaneID == "" && p.Cfg.Discover && !isDiscovered(discovered, key)
		if finished || stale {
			delete(st.PRs, key)
		}
	}
	return deliveries, titles
}

// unlinkDeadPanes keeps tracking PRs whose pane is gone, but notify-only. Panes
// of a session that isn't running are left alone: they may come back with it.
func (p *Poller) unlinkDeadPanes(ctx context.Context) error {
	st, err := p.Store.Read()
	if err != nil {
		return err
	}
	dead := map[string]bool{}
	alive := map[string]bool{}
	for k, e := range st.PRs {
		if e.PaneID == "" {
			continue
		}
		h := p.Herdr.In(e.Session)
		up, seen := alive[e.Session]
		if !seen {
			up = h.Ping(ctx) == nil
			alive[e.Session] = up
		}
		if up && !h.PaneExists(ctx, e.PaneID) {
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
				e.PaneID, e.PaneTitle, e.Session = "", "", ""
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

func isDiscovered(discovered map[string]string, key string) bool {
	_, ok := discovered[key]
	return ok
}
