// Package tracking decides which PRs pr-herdr tracks: it suggests the PRs the
// [discover] queries find, and tracks or untracks a PR. It reaches GitHub, the
// state and herdr only through the ports declared here.
package tracking

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"github.com/sbouchardet/pr-herdr/internal/config"
	"github.com/sbouchardet/pr-herdr/internal/diff"
	"github.com/sbouchardet/pr-herdr/internal/github"
	"github.com/sbouchardet/pr-herdr/internal/state"
)

// PRSource is what the core needs from GitHub.
type PRSource interface {
	SearchPRs(ctx context.Context, query string) ([]string, error)
	FetchPR(ctx context.Context, key string) (*github.Snapshot, error)
}

// TrackedStore reads and updates the tracked PRs.
type TrackedStore interface {
	Read() (*state.State, error)
	Update(fn func(*state.State) error) error
}

// Panes is what the core needs from herdr. session "" is the caller's own session.
type Panes interface {
	OpenTab(ctx context.Context, session, workspace, label, cwd string) (paneID string, err error)
	SetTitle(ctx context.Context, session, paneID, title string) error
	DescribePane(ctx context.Context, session, paneID string) (PaneInfo, error)
	LabelPane(ctx context.Context, session, paneID, label string) error
	// LabelTab renames the tab paneID is in.
	LabelTab(ctx context.Context, session, paneID, label string) error
	StartAgent(ctx context.Context, session, paneID, name, kind string) error
	PromptAgent(ctx context.Context, session, paneID, text string) error
}

// PaneInfo is what Panes.DescribePane reads about a pane.
type PaneInfo struct {
	Workspace string
	Agent     string   // "" = no agent runs in the pane
	TabPanes  []string // panes of the pane's tab, the pane included; nil = unknown
}

// Location is the pane a tracked PR is linked to.
type Location struct {
	Session   string
	Workspace string // "" = unknown (herdr could not say, or a 0.1 entry)
	PaneID    string
}

// String is the short form shown to the user, e.g. "app PRs · w2:p1".
func (l Location) String() string {
	where := l.PaneID
	if l.Workspace != "" {
		where = l.Workspace + " · " + where
	}
	if l.Session != "" && l.Session != config.DefaultSession {
		where = l.Session + "/" + where
	}
	return where
}

// Target is where Track links a PR.
type Target struct {
	PaneID     string // "" = a new tab, from the repo's Destination
	Session    string // session of PaneID; "" = the caller's own
	DeferAgent bool   // link and label only; the agent and start_prompt wait for StartAgent
}

// Selection picks what Untrack removes.
type Selection struct {
	Key     string // set: that PR
	PaneID  string // Key unset: every PR linked to this pane
	Session string // session of PaneID; "" and "default" are the same one
}

// TrackResult is what Track did: where the PR is tracked and which steps ran.
// With an error and a Location.PaneID, the PR is tracked but a later step failed.
type TrackResult struct {
	Location       Location
	AlreadyTracked bool // the PR keeps the pane it had; nothing was opened or started
	OpenedTab      bool
	AgentStarted   bool
	PromptSent     bool
	AgentDeferred  bool // Target.DeferAgent held back an agent or start_prompt: call StartAgent
}

// Tracker starts tracking PRs.
type Tracker interface {
	Track(ctx context.Context, key string, to Target) (TrackResult, error)
}

// Untracker stops tracking PRs.
type Untracker interface {
	Untrack(ctx context.Context, sel Selection) ([]string, error)
}

// UntrackedTitlePrefix starts the title of a pane whose PR is no longer tracked.
const UntrackedTitlePrefix = "⊘ untracked · "

// ErrNoWorkspace means neither [defaults] nor the PR's repo names a workspace for its tab.
var ErrNoWorkspace = errors.New("no workspace to open the PR's tab in: set workspace in [defaults] or in the repo's [[repos]] entry")

// Tracking implements Tracker and Untracker.
type Tracking struct {
	Cfg   *config.Config
	GH    PRSource
	Store TrackedStore
	Panes Panes
	Log   *slog.Logger
}

// Track links an open PR to to.PaneID, or opens a tab for it from its repo's
// Destination when to names no pane or a pane that tracks another PR; either
// way it labels the PR's tab (or pane), starts the Destination's agent and
// sends start_prompt. A PR already tracked keeps its pane unless to names a
// pane it can take. The PR is stored under GitHub's spelling of its key,
// whatever case key has.
func (t *Tracking) Track(ctx context.Context, key string, to Target) (TrackResult, error) {
	snap, err := t.GH.FetchPR(ctx, key)
	if err != nil {
		return TrackResult{}, err
	}
	if snap == nil {
		return TrackResult{}, fmt.Errorf("%s not found (or no access with your GitHub token)", key)
	}
	if !trackable(*snap) {
		return TrackResult{}, fmt.Errorf("%s is %s; only open PRs can be tracked", key, strings.ToLower(snap.State))
	}
	key = snap.Ref()
	st, err := t.Store.Read()
	if err != nil {
		return TrackResult{}, err
	}
	if to.PaneID != "" && !tracksAnother(st, key, to) {
		return t.link(ctx, key, *snap, to)
	}
	if e, ok := st.PRs[key]; ok && e.PaneID != "" {
		return TrackResult{Location: Location{Session: e.Session, Workspace: e.Workspace, PaneID: e.PaneID}, AlreadyTracked: true}, nil
	}
	return t.openTab(ctx, key, *snap)
}

func (t *Tracking) link(ctx context.Context, key string, snap github.Snapshot, to Target) (TrackResult, error) {
	line := diff.StatusLine(snap)
	pane, err := t.Panes.DescribePane(ctx, to.Session, to.PaneID)
	atShell := err == nil && pane.Agent == ""
	if err != nil {
		t.Log.Warn("describe the pane", "pr", key, "session", to.Session, "pane", to.PaneID, "err", err)
	}
	var left *Location
	var settled bool
	var tabLabel string
	err = t.Store.Update(func(st *state.State) error {
		e, ok := st.PRs[key]
		if !ok {
			e = &state.Entry{Snapshot: &snap}
			st.PRs[key] = e
		}
		settled = e.PaneID == to.PaneID && sameSession(e.Session, to.Session)
		if e.PaneID != "" && !settled {
			left = &Location{Session: e.Session, PaneID: e.PaneID}
		}
		e.Source, e.PaneID, e.Session, e.Workspace, e.PaneTitle = state.SourceManual, to.PaneID, to.Session, pane.Workspace, line
		tabLabel = strings.Join(keysIn(st, pane.TabPanes, to.Session), ", ")
		return nil
	})
	if err != nil {
		return TrackResult{}, err
	}
	t.setTitle(ctx, key, to.Session, to.PaneID, line)
	if left != nil {
		t.setTitle(ctx, key, left.Session, left.PaneID, UntrackedTitlePrefix+line)
	}
	res := TrackResult{Location: Location{Session: to.Session, Workspace: pane.Workspace, PaneID: to.PaneID}}
	if settled {
		return res, nil
	}
	t.label(ctx, key, to, len(pane.TabPanes), tabLabel)
	d := t.Cfg.DestinationFor(snap.Repo)
	if to.DeferAgent {
		res.AgentDeferred = d.Agent != ""
		return res, nil
	}
	return t.brief(ctx, key, snap, d, atShell, res)
}

// StartAgent does what Track deferred for to.DeferAgent: it starts the
// Destination's agent in the PR's pane unless one runs there, and sends
// start_prompt. It fails if the PR is no longer tracked in to.PaneID.
func (t *Tracking) StartAgent(ctx context.Context, key string, to Target) (TrackResult, error) {
	st, err := t.Store.Read()
	if err != nil {
		return TrackResult{}, err
	}
	e, ok := st.PRs[key]
	if !ok || e.PaneID != to.PaneID || !sameSession(e.Session, to.Session) || e.Snapshot == nil {
		return TrackResult{}, fmt.Errorf("%s is no longer tracked in pane %s", key, to.PaneID)
	}
	pane, err := t.Panes.DescribePane(ctx, to.Session, to.PaneID)
	if err != nil {
		t.Log.Warn("describe the pane", "pr", key, "session", to.Session, "pane", to.PaneID, "err", err)
	}
	res := TrackResult{Location: Location{Session: e.Session, Workspace: e.Workspace, PaneID: e.PaneID}}
	return t.brief(ctx, key, *e.Snapshot, t.Cfg.DestinationFor(e.Snapshot.Repo), err == nil && pane.Agent == "", res)
}

func (t *Tracking) openTab(ctx context.Context, key string, snap github.Snapshot) (TrackResult, error) {
	d := t.Cfg.DestinationFor(snap.Repo)
	if d.Workspace == "" {
		return TrackResult{}, fmt.Errorf("%s: %w", key, ErrNoWorkspace)
	}
	pane, err := t.Panes.OpenTab(ctx, d.Session, d.Workspace, key, d.Cwd)
	if err != nil {
		return TrackResult{}, fmt.Errorf("open a tab for %s: %w", key, err)
	}
	res := TrackResult{Location: Location{Session: d.Session, Workspace: d.Workspace, PaneID: pane}, OpenedTab: true}
	line := diff.StatusLine(snap)
	var earlier *Location
	err = t.Store.Update(func(st *state.State) error {
		if e, ok := st.PRs[key]; ok && e.PaneID != "" {
			earlier = &Location{Session: e.Session, Workspace: e.Workspace, PaneID: e.PaneID}
			return nil
		}
		st.PRs[key] = &state.Entry{
			Source: state.SourceDiscovered, Snapshot: &snap, PaneTitle: line,
			PaneID: pane, Session: d.Session, Workspace: d.Workspace,
		}
		return nil
	})
	if err != nil {
		t.setTitle(ctx, key, d.Session, pane, UntrackedTitlePrefix+line)
		return TrackResult{}, fmt.Errorf("%s: opened %s but saving the state failed: %w", key, pane, err)
	}
	if earlier != nil {
		t.setTitle(ctx, key, d.Session, pane, UntrackedTitlePrefix+line)
		return TrackResult{Location: *earlier, AlreadyTracked: true}, nil
	}
	t.setTitle(ctx, key, d.Session, pane, line)
	return t.brief(ctx, key, snap, d, true, res)
}

func (t *Tracking) brief(ctx context.Context, key string, snap github.Snapshot, d config.Destination, startAgent bool, res TrackResult) (TrackResult, error) {
	loc := res.Location
	if d.Agent == "" {
		return res, nil
	}
	if startAgent {
		if err := t.Panes.StartAgent(ctx, loc.Session, loc.PaneID, agentName(snap), d.Agent); err != nil {
			return res, fmt.Errorf("tracking %s in %s, but starting %s failed: %w", key, loc, d.Agent, err)
		}
		res.AgentStarted = true
	}
	if d.StartPrompt == "" {
		return res, nil
	}
	if err := t.Panes.PromptAgent(ctx, loc.Session, loc.PaneID, startPrompt(d.StartPrompt, snap, loc.PaneID)); err != nil {
		return res, fmt.Errorf("tracking %s in %s, but sending start_prompt failed: %w", key, loc, err)
	}
	res.PromptSent = true
	return res, nil
}

// Untrack stops tracking the selected PRs and returns their keys, sorted. Their
// panes stay open, titled UntrackedTitlePrefix + status.
func (t *Tracking) Untrack(ctx context.Context, sel Selection) ([]string, error) {
	removed := map[string]*state.Entry{}
	err := t.Store.Update(func(st *state.State) error {
		for k, e := range st.PRs {
			inPane := e.PaneID == sel.PaneID && sameSession(e.Session, sel.Session)
			if (sel.Key != "" && k == sel.Key) || (sel.Key == "" && inPane) {
				removed[k] = e
				delete(st.PRs, k)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(removed))
	for k, e := range removed {
		keys = append(keys, k)
		if e.PaneID != "" && e.Snapshot != nil {
			t.setTitle(ctx, k, e.Session, e.PaneID, UntrackedTitlePrefix+diff.StatusLine(*e.Snapshot))
		}
	}
	sort.Strings(keys)
	return keys, nil
}

func (t *Tracking) label(ctx context.Context, key string, to Target, tabPanes int, tabLabel string) {
	switch tabPanes {
	case 0:
		return
	case 1:
		tabLabel = key
	default:
		if err := t.Panes.LabelPane(ctx, to.Session, to.PaneID, key); err != nil {
			t.Log.Warn("label the pane", "pr", key, "session", to.Session, "pane", to.PaneID, "err", err)
		}
	}
	if err := t.Panes.LabelTab(ctx, to.Session, to.PaneID, tabLabel); err != nil {
		t.Log.Warn("label the tab", "pr", key, "session", to.Session, "pane", to.PaneID, "err", err)
	}
}

func keysIn(st *state.State, panes []string, session string) []string {
	var keys []string
	for _, p := range panes {
		var inPane []string
		for k, e := range st.PRs {
			if e.PaneID == p && sameSession(e.Session, session) {
				inPane = append(inPane, k)
			}
		}
		sort.Strings(inPane)
		keys = append(keys, inPane...)
	}
	return keys
}

func trackable(s github.Snapshot) bool { return s.State == "OPEN" }

func tracksAnother(st *state.State, key string, to Target) bool {
	for k, e := range st.PRs {
		if k != key && e.PaneID == to.PaneID && sameSession(e.Session, to.Session) {
			return true
		}
	}
	return false
}

func startPrompt(template string, s github.Snapshot, pane string) string {
	return diff.Render(template, "", diff.Vars(diff.Event{Key: s.Ref(), Actor: s.Author}, s, pane))
}

func sameSession(a, b string) bool {
	return cmp.Or(a, config.DefaultSession) == cmp.Or(b, config.DefaultSession)
}

func (t *Tracking) setTitle(ctx context.Context, key, session, pane, title string) {
	if err := t.Panes.SetTitle(ctx, session, pane, title); err != nil {
		t.Log.Warn("set pane title", "pr", key, "session", session, "pane", pane, "err", err)
	}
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
