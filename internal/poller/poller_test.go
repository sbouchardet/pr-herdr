package poller

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/sbouchardet/pr-herdr/internal/config"
	"github.com/sbouchardet/pr-herdr/internal/github"
	"github.com/sbouchardet/pr-herdr/internal/herdr/herdrtest"
	"github.com/sbouchardet/pr-herdr/internal/notify"
	"github.com/sbouchardet/pr-herdr/internal/rules"
	"github.com/sbouchardet/pr-herdr/internal/state"
)

type fakeGH struct {
	prs     map[string]*github.Snapshot
	search  []string            // answer to every query not in byQuery
	byQuery map[string][]string // answer to a given query
	failing bool                // every search fails
}

func (f *fakeGH) SearchPRs(_ context.Context, q string) ([]string, error) {
	if f.failing {
		return nil, errors.New("search failed")
	}
	if keys, ok := f.byQuery[q]; ok {
		return keys, nil
	}
	return f.search, nil
}
func (f *fakeGH) FetchPR(_ context.Context, k string) (*github.Snapshot, error) {
	return f.prs[k], nil
}

func snap(mod func(*github.Snapshot)) *github.Snapshot {
	s := &github.Snapshot{Repo: "acme/app", Number: 7, Title: "T", URL: "https://x/7", State: "OPEN", HeadSHA: "a", CI: "PENDING"}
	if mod != nil {
		mod(s)
	}
	return s
}

func setup(t *testing.T) (*Poller, *fakeGH, *herdrtest.Fake) {
	t.Helper()
	cfg, err := config.Parse("")
	if err != nil {
		t.Fatal(err)
	}
	h := &herdrtest.Fake{}
	ns, err := notify.Build(cfg.Notifiers, notify.Deps{Herdr: h})
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	gh := &fakeGH{prs: map[string]*github.Snapshot{}}
	p := &Poller{
		Cfg: cfg, GH: gh, Herdr: h, Log: log, Store: state.Store{Dir: t.TempDir()},
		Exec: &rules.Executor{Notifiers: ns, DefaultNotifiers: cfg.Notifiers, Herdr: h, Log: log},
	}
	return p, gh, h
}

func calls(h *herdrtest.Fake, prefix string) int {
	n := 0
	for _, c := range h.Recorded() {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func TestLinkedPRPromptsOnChangesRequested(t *testing.T) {
	p, gh, h := setup(t)
	ctx := context.Background()
	_ = p.Store.Update(func(st *state.State) error {
		st.PRs["acme/app#7"] = &state.Entry{PaneID: "w1:p1", Source: state.SourceManual}
		return nil
	})
	gh.prs["acme/app#7"] = snap(nil)
	if res, err := p.Cycle(ctx, false); err != nil || len(res.Events) != 0 {
		t.Fatalf("baseline cycle: %v %+v", err, res)
	}
	if !slices.Contains(h.Recorded(), "title | w1:p1 | PR #7 · CI …") {
		t.Fatalf("pane title not set: %v", h.Recorded())
	}

	gh.prs["acme/app#7"] = snap(func(s *github.Snapshot) {
		s.Reviews = []github.Review{{ID: "r1", State: "CHANGES_REQUESTED", Author: "bob"}}
	})
	res, err := p.Cycle(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 1 || res.Events[0].Kind != "review.changes_requested" {
		t.Fatalf("events %+v", res.Events)
	}
	if calls(h, "notify") != 1 || calls(h, "prompt | w1:p1") != 1 {
		t.Fatalf("calls %v", h.Recorded())
	}
}

func TestDiscoveredOnlyNotifiesAndMergedIsDropped(t *testing.T) {
	p, gh, h := setup(t)
	ctx := context.Background()
	gh.search = []string{"acme/app#7"}
	gh.prs["acme/app#7"] = snap(nil)
	_, _ = p.Cycle(ctx, false)
	gh.prs["acme/app#7"] = snap(func(s *github.Snapshot) { s.CI, s.State = "FAILURE", "MERGED" })
	if _, err := p.Cycle(ctx, false); err != nil {
		t.Fatal(err)
	}
	if calls(h, "prompt") != 0 || calls(h, "notify") != 2 {
		t.Fatalf("calls %v", h.Recorded())
	}
	st, _ := p.Store.Read()
	if _, ok := st.PRs["acme/app#7"]; ok {
		t.Fatal("merged PR should be dropped")
	}
}

func TestDryRunChangesNothing(t *testing.T) {
	p, gh, h := setup(t)
	ctx := context.Background()
	_ = p.Store.Update(func(st *state.State) error {
		st.PRs["acme/app#7"] = &state.Entry{PaneID: "w1:p1", Source: state.SourceManual, Snapshot: snap(nil)}
		return nil
	})
	gh.prs["acme/app#7"] = snap(func(s *github.Snapshot) { s.CI = "FAILURE" })
	for range 2 { // same answer twice: nothing was consumed
		res, err := p.Cycle(ctx, true)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Events) != 1 || len(res.Actions) != 2 || !res.DryRun {
			t.Fatalf("dry run result %+v", res)
		}
	}
	if len(h.Recorded()) != 0 {
		t.Fatalf("dry run touched herdr: %v", h.Recorded())
	}
	st, _ := p.Store.Read()
	if st.PRs["acme/app#7"].Snapshot.CI != "PENDING" {
		t.Fatal("dry run saved state")
	}
}

func TestDeadPaneIsUnlinked(t *testing.T) {
	p, gh, h := setup(t)
	h.Panes = map[string]bool{} // no pane exists
	_ = p.Store.Update(func(st *state.State) error {
		st.PRs["acme/app#7"] = &state.Entry{PaneID: "w1:p1", Source: state.SourceManual, Snapshot: snap(nil)}
		return nil
	})
	gh.prs["acme/app#7"] = snap(func(s *github.Snapshot) { s.CI = "FAILURE" })
	if _, err := p.Cycle(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if calls(h, "prompt") != 0 {
		t.Fatalf("prompted a dead pane: %v", h.Recorded())
	}
	st, _ := p.Store.Read()
	if st.PRs["acme/app#7"].PaneID != "" {
		t.Fatal("dead pane not unlinked")
	}
}

const reposConfig = `
[[rules]]
on = "*"
action = "notify"

[[repos]]
repo = "acme/app"
session = "work"
workspace = "app PRs"
cwd = "/src/app"
agent = "claude"

  [[repos.rules]]
  on = "ci.failed"
  action = "prompt"
  template = "fix CI on {repo}#{number}"

[[repos]]
repo = "acme/lib"
`

func withConfig(t *testing.T, p *Poller, data string) {
	t.Helper()
	cfg, err := config.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	p.Cfg = cfg
}

func TestReposFilterDiscovery(t *testing.T) {
	p, gh, _ := setup(t)
	withConfig(t, p, reposConfig)
	gh.search = []string{"acme/app#7", "acme/lib#1", "other/repo#3"}
	for _, k := range gh.search {
		gh.prs[k] = snap(nil)
	}
	if _, err := p.Cycle(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	st, _ := p.Store.Read()
	if _, ok := st.PRs["other/repo#3"]; ok || len(st.PRs) != 2 {
		t.Fatalf("tracked %v; want only the repos' PRs", sortedKeys(st.PRs))
	}
}

func TestRepoPRGetsATabOnce(t *testing.T) {
	p, gh, h := setup(t)
	withConfig(t, p, reposConfig)
	ctx := context.Background()
	gh.search = []string{"acme/app#7", "acme/lib#1"}
	gh.prs["acme/app#7"] = snap(nil)
	gh.prs["acme/lib#1"] = snap(func(s *github.Snapshot) { s.Repo, s.Number = "acme/lib", 1 })

	res, err := p.Cycle(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"open@work | app PRs | acme/app#7 | /src/app",
		"title@work | t1:p1 | PR #7 · CI …",
		"agent@work | t1:p1 | app-7 | claude",
	}
	if got := h.Recorded(); !slices.Equal(got, want) {
		t.Fatalf("calls\n got %q\nwant %q", got, want)
	}
	if len(res.Placed) != 1 || res.Placed[0].PaneID != "t1:p1" {
		t.Fatalf("placed %+v", res.Placed)
	}
	st, _ := p.Store.Read()
	if e := st.PRs["acme/app#7"]; e.PaneID != "t1:p1" || e.Session != "work" || !e.Placed {
		t.Fatalf("entry %+v", e)
	}
	if st.PRs["acme/lib#1"].PaneID != "" {
		t.Fatal("repo without workspace got a pane")
	}

	// The repo rule prompts the agent in that session's pane.
	gh.prs["acme/app#7"] = snap(func(s *github.Snapshot) { s.CI = "FAILURE" })
	if _, err := p.Cycle(ctx, false); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(h.Recorded(), "prompt@work | t1:p1 | fix CI on acme/app#7") {
		t.Fatalf("no repo prompt: %v", h.Recorded())
	}
	if calls(h, "prompt | ") != 0 {
		t.Fatalf("lib or global rules prompted: %v", h.Recorded())
	}

	// The user closes the tab: unlinked, and not reopened.
	h.Panes = map[string]bool{}
	if _, err := p.Cycle(ctx, false); err != nil {
		t.Fatal(err)
	}
	if calls(h, "open") != 1 {
		t.Fatalf("tab reopened: %v", h.Recorded())
	}
	st, _ = p.Store.Read()
	if e := st.PRs["acme/app#7"]; e.PaneID != "" || !e.Placed {
		t.Fatalf("entry after close %+v", e)
	}
}

func TestTabWaitsForItsSession(t *testing.T) {
	p, gh, h := setup(t)
	withConfig(t, p, reposConfig)
	h.DeadSessions = map[string]bool{"work": true}
	gh.search = []string{"acme/app#7"}
	gh.prs["acme/app#7"] = snap(nil)
	ctx := context.Background()
	if _, err := p.Cycle(ctx, false); err != nil {
		t.Fatal(err)
	}
	if calls(h, "open") != 0 {
		t.Fatalf("opened a tab in a dead session: %v", h.Recorded())
	}
	h.DeadSessions = nil
	if _, err := p.Cycle(ctx, false); err != nil {
		t.Fatal(err)
	}
	if calls(h, "open@work") != 1 {
		t.Fatalf("tab not opened once the session is up: %v", h.Recorded())
	}
	// Session goes down again: the pane is kept, not unlinked.
	h.DeadSessions = map[string]bool{"work": true}
	h.Panes = map[string]bool{}
	if _, err := p.Cycle(ctx, false); err != nil {
		t.Fatal(err)
	}
	st, _ := p.Store.Read()
	if st.PRs["acme/app#7"].PaneID == "" {
		t.Fatal("pane unlinked while its session was down")
	}
}

func TestFailedTabIsRetried(t *testing.T) {
	p, gh, h := setup(t)
	withConfig(t, p, reposConfig)
	h.FailOpen = true
	gh.search = []string{"acme/app#7"}
	gh.prs["acme/app#7"] = snap(nil)
	ctx := context.Background()
	res, err := p.Cycle(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Errors) != 1 || res.Placed[0].Error == "" {
		t.Fatalf("failure not reported: %+v", res)
	}
	h.FailOpen = false
	if _, err := p.Cycle(ctx, false); err != nil {
		t.Fatal(err)
	}
	if calls(h, "open@work") != 2 || calls(h, "agent@work") != 1 {
		t.Fatalf("not retried: %v", h.Recorded())
	}
}

func TestDryRunPlansTabs(t *testing.T) {
	p, gh, h := setup(t)
	withConfig(t, p, reposConfig)
	gh.search = []string{"acme/app#7"}
	gh.prs["acme/app#7"] = snap(nil)
	res, err := p.Cycle(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Placed) != 1 || res.Placed[0].PaneID != "" || res.Placed[0].Workspace != "app PRs" {
		t.Fatalf("placed %+v", res.Placed)
	}
	if calls(h, "open") != 0 {
		t.Fatalf("dry run opened a tab: %v", h.Recorded())
	}
}

func TestManuallyTrackedPRGetsNoTab(t *testing.T) {
	p, gh, h := setup(t)
	withConfig(t, p, reposConfig)
	_ = p.Store.Update(func(st *state.State) error {
		st.PRs["acme/app#7"] = &state.Entry{Source: state.SourceManual, Placed: true}
		return nil
	})
	gh.prs["acme/app#7"] = snap(nil)
	if _, err := p.Cycle(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if calls(h, "open") != 0 {
		t.Fatalf("opened a tab for a --no-pane PR: %v", h.Recorded())
	}
}

func TestAgentName(t *testing.T) {
	valid := regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	for repo, want := range map[string]string{
		"acme/app":                        "app-7",
		"Acme/My.App":                     "my-app-7",
		"acme/1lib":                       "pr-1lib-7",
		"acme/" + strings.Repeat("x", 40): strings.Repeat("x", 30) + "-7",
	} {
		got := agentName(github.Snapshot{Repo: repo, Number: 7})
		if got != want || !valid.MatchString(got) {
			t.Errorf("agentName(%s) = %q, want %q", repo, got, want)
		}
	}
}

func TestRepoWithoutSessionOpensInDefault(t *testing.T) {
	p, gh, h := setup(t)
	withConfig(t, p, "[[repos]]\nrepo = \"acme/app\"\nworkspace = \"app PRs\"\n")
	gh.search = []string{"acme/app#7"}
	gh.prs["acme/app#7"] = snap(nil)
	res, err := p.Cycle(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if calls(h, "open@default | app PRs | acme/app#7") != 1 || res.Placed[0].Session != "default" {
		t.Fatalf("calls %v, placed %+v", h.Recorded(), res.Placed)
	}
	st, _ := p.Store.Read()
	if st.PRs["acme/app#7"].Session != "default" {
		t.Fatalf("entry session %q", st.PRs["acme/app#7"].Session)
	}
}

const discoverConfig = `
[discover]
queries = ["mine", "reviews"]

[[rules]] # no wildcard matches pr.discovered
on = ["*", "pr.*"]
action = "notify"

[[repos]]
repo = "acme/app"
session = "work"
workspace = "app PRs"
agent = "claude"

  [[repos.rules]]
  on = "pr.discovered"
  action = "prompt"
  template = "review {url} ({actor}, {detail})"

[[repos]]
repo = "acme/lib"

  [[repos.rules]]
  on = "pr.discovered"
  template = "new {key}"
`

// discoverSetup returns a poller past its baseline cycle (which found nothing),
// with acme/app#7 (a repo with a workspace) and acme/lib#1 (without) on GitHub.
func discoverSetup(t *testing.T) (*Poller, *fakeGH, *herdrtest.Fake) {
	t.Helper()
	p, gh, h := setup(t)
	withConfig(t, p, discoverConfig)
	gh.prs["acme/app#7"] = snap(func(s *github.Snapshot) { s.Author = "alice" })
	gh.prs["acme/lib#1"] = snap(func(s *github.Snapshot) { s.Repo, s.Number, s.Author = "acme/lib", 1, "bob" })
	if _, err := p.Cycle(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	return p, gh, h
}

func kinds(res *Result) []string {
	var out []string
	for _, e := range res.Events {
		out = append(out, e.Kind)
	}
	return out
}

func TestDiscoveredPRIsPromptedAfterItsTab(t *testing.T) {
	p, gh, h := discoverSetup(t)
	ctx := context.Background()
	gh.byQuery = map[string][]string{"reviews": {"acme/app#7"}}
	res, err := p.Cycle(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"open@work | app PRs | acme/app#7 | ",
		"title@work | t1:p1 | PR #7 · CI …",
		"agent@work | t1:p1 | app-7 | claude",
		"prompt@work | t1:p1 | review https://x/7 (alice, reviews)",
	}
	if got := h.Recorded(); !slices.Equal(got, want) {
		t.Fatalf("calls\n got %q\nwant %q", got, want)
	}
	if !slices.Equal(kinds(res), []string{"pr.discovered"}) {
		t.Fatalf("events %+v", res.Events)
	}
	if _, err := p.Cycle(ctx, false); err != nil {
		t.Fatal(err)
	}
	if calls(h, "prompt") != 1 {
		t.Fatalf("announced twice: %v", h.Recorded())
	}
	if st, _ := p.Store.Read(); st.PRs["acme/app#7"].Discovered != "" {
		t.Fatal("pending event not cleared")
	}
}

func TestFirstSearchesAreABaseline(t *testing.T) {
	p, gh, h := setup(t)
	withConfig(t, p, discoverConfig)
	ctx := context.Background()
	gh.search = []string{"acme/lib#1"}
	gh.prs["acme/lib#1"] = snap(func(s *github.Snapshot) { s.Repo, s.Number = "acme/lib", 1 })

	gh.failing = true // no baseline until every search answers
	if _, err := p.Cycle(ctx, false); err != nil {
		t.Fatal(err)
	}
	gh.failing = false
	for range 2 {
		res, err := p.Cycle(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Events) != 0 {
			t.Fatalf("baseline emitted %+v", res.Events)
		}
	}
	if calls(h, "notify") != 0 {
		t.Fatalf("calls %v", h.Recorded())
	}
}

func TestTrackedPRIsNotAnnounced(t *testing.T) {
	p, gh, _ := discoverSetup(t)
	_ = p.Store.Update(func(st *state.State) error {
		st.PRs["acme/lib#1"] = &state.Entry{Source: state.SourceManual, Placed: true}
		return nil
	})
	gh.search = []string{"acme/lib#1"} // found by a search too, but already tracked
	res, err := p.Cycle(context.Background(), false)
	if err != nil || len(res.Events) != 0 {
		t.Fatalf("%v %+v", err, res)
	}
}

func TestAnnounceWaitsForTheTab(t *testing.T) {
	p, gh, h := discoverSetup(t)
	ctx := context.Background()
	h.DeadSessions = map[string]bool{"work": true}
	gh.search = []string{"acme/app#7"}
	if res, err := p.Cycle(ctx, false); err != nil || len(res.Events) != 0 {
		t.Fatalf("announced without a pane: %v %+v", err, res)
	}
	if st, _ := p.Store.Read(); st.PRs["acme/app#7"].Discovered != "mine" {
		t.Fatalf("pending event lost: %+v", st.PRs["acme/app#7"])
	}
	h.DeadSessions = nil
	if _, err := p.Cycle(ctx, false); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(h.Recorded(), "prompt@work | t1:p1 | review https://x/7 (alice, mine)") {
		t.Fatalf("not announced once the tab opened: %v", h.Recorded())
	}
}

func TestPRWithoutTabIsAnnouncedAtOnceAndAgainWhenBack(t *testing.T) {
	p, gh, h := discoverSetup(t)
	ctx := context.Background()
	gh.search = []string{"acme/lib#1"}
	if _, err := p.Cycle(ctx, false); err != nil {
		t.Fatal(err)
	}
	if calls(h, "notify | new acme/lib#1") != 1 {
		t.Fatalf("calls %v", h.Recorded())
	}
	gh.search = nil // leaves the results: dropped
	if _, err := p.Cycle(ctx, false); err != nil {
		t.Fatal(err)
	}
	gh.search = []string{"acme/lib#1"}
	if _, err := p.Cycle(ctx, false); err != nil {
		t.Fatal(err)
	}
	if calls(h, "notify | new acme/lib#1") != 2 {
		t.Fatalf("not announced again: %v", h.Recorded())
	}
}

func TestDryRunPlansTheAnnounce(t *testing.T) {
	p, gh, h := discoverSetup(t)
	gh.search = []string{"acme/app#7"}
	for range 2 { // nothing was consumed
		res, err := p.Cycle(context.Background(), true)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Actions) != 1 || res.Actions[0].Kind != "prompt" || res.Actions[0].PaneID != newTabPane || res.Actions[0].Session != "work" {
			t.Fatalf("actions %+v", res.Actions)
		}
	}
	if len(h.Recorded()) != 0 {
		t.Fatalf("dry run touched herdr: %v", h.Recorded())
	}
	if st, _ := p.Store.Read(); len(st.PRs) != 0 {
		t.Fatal("dry run saved state")
	}
}
