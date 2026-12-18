package poller

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/sbouchardet/pr-herdr/internal/config"
	"github.com/sbouchardet/pr-herdr/internal/github"
	"github.com/sbouchardet/pr-herdr/internal/herdr"
	"github.com/sbouchardet/pr-herdr/internal/herdr/herdrtest"
	"github.com/sbouchardet/pr-herdr/internal/notify"
	"github.com/sbouchardet/pr-herdr/internal/rules"
	"github.com/sbouchardet/pr-herdr/internal/state"
)

type fakeGH struct {
	prs  map[string]*github.Snapshot
	fail map[string]bool
}

func (f *fakeGH) FetchPR(_ context.Context, k string) (*github.Snapshot, error) {
	if f.fail[k] {
		return nil, errors.New("github: timeout")
	}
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
	if !slices.Contains(h.Recorded(), "title | w1:p1 | PR #7 · CI … | pr=acme/app#7 pr_status=CI …") {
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

func TestMergedPRIsDroppedAfterItsEvent(t *testing.T) {
	p, gh, h := setup(t)
	ctx := context.Background()
	_ = p.Store.Update(func(st *state.State) error {
		st.PRs["acme/app#7"] = &state.Entry{PaneID: "w1:p1", Source: state.SourceManual, Snapshot: snap(nil)}
		return nil
	})
	gh.prs["acme/app#7"] = snap(func(s *github.Snapshot) { s.State = "MERGED" })
	res, err := p.Cycle(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 1 || res.Events[0].Kind != "pr.merged" || calls(h, "notify") != 1 {
		t.Fatalf("events %+v, calls %v", res.Events, h.Recorded())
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

func TestDeadPaneIsUntracked(t *testing.T) {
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
	if calls(h, "prompt") != 0 || calls(h, "notify") != 0 {
		t.Fatalf("acted on an untracked PR: %v", h.Recorded())
	}
	st, _ := p.Store.Read()
	if _, ok := st.PRs["acme/app#7"]; ok {
		t.Fatal("PR of a dead pane still tracked")
	}
}

func TestPaneOfAStoppedSessionStaysTracked(t *testing.T) {
	p, gh, h := setup(t)
	h.Panes = map[string]bool{}
	h.DeadSessions = map[string]bool{"work": true}
	_ = p.Store.Update(func(st *state.State) error {
		st.PRs["acme/app#7"] = &state.Entry{PaneID: "w1:p1", Session: "work", Snapshot: snap(nil)}
		return nil
	})
	gh.prs["acme/app#7"] = snap(nil)
	if _, err := p.Cycle(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	st, _ := p.Store.Read()
	if e, ok := st.PRs["acme/app#7"]; !ok || e.PaneID != "w1:p1" {
		t.Fatalf("entry %+v", e)
	}
}

func TestPanelessEntryFromOldStateIsUntracked(t *testing.T) {
	p, gh, _ := setup(t)
	old := `{"version":1,"baselined":true,"prs":{
	  "acme/app#7":{"pane_id":"","source":"discovered","placed":true,"discovered":"q","snapshot":null},
	  "acme/app#8":{"pane_id":"w1:p1","source":"manual","snapshot":null}}}`
	if err := os.WriteFile(filepath.Join(p.Store.Dir, "state.json"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	gh.prs["acme/app#7"] = snap(nil)
	gh.prs["acme/app#8"] = snap(func(s *github.Snapshot) { s.Number = 8 })
	if _, err := p.Cycle(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	st, err := p.Store.Read()
	if err != nil {
		t.Fatal(err)
	}
	if keys := sortedKeys(st.PRs); !slices.Equal(keys, []string{"acme/app#8"}) {
		t.Fatalf("tracked %v", keys)
	}
}

// relinkingHerdr relinks the PR to another pane while the cycle checks the old one.
type relinkingHerdr struct {
	*herdrtest.Fake
	store state.Store
}

func (r relinkingHerdr) In(string) herdr.Client { return r }

func (r relinkingHerdr) PaneExists(_ context.Context, pane string) bool {
	_ = r.store.Update(func(st *state.State) error {
		st.PRs["acme/app#7"].PaneID = "w2:p1"
		return nil
	})
	return false
}

func TestPaneRelinkedDuringTheCheckStaysTracked(t *testing.T) {
	p, gh, h := setup(t)
	p.Herdr = relinkingHerdr{h, p.Store}
	_ = p.Store.Update(func(st *state.State) error {
		st.PRs["acme/app#7"] = &state.Entry{PaneID: "w1:p1", Snapshot: snap(nil)}
		return nil
	})
	gh.prs["acme/app#7"] = snap(nil)
	if _, err := p.Cycle(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	st, _ := p.Store.Read()
	if e, ok := st.PRs["acme/app#7"]; !ok || e.PaneID != "w2:p1" {
		t.Fatalf("entry %+v", e)
	}
}

type cancellingHerdr struct {
	*herdrtest.Fake
	cancel context.CancelFunc
}

func (c cancellingHerdr) In(string) herdr.Client { return c }

func (c cancellingHerdr) Ping(context.Context) error {
	c.cancel()
	return nil
}

func (c cancellingHerdr) PaneExists(ctx context.Context, _ string) bool { return ctx.Err() == nil }

func TestStopDuringThePaneCheckKeepsLivePanes(t *testing.T) {
	p, gh, h := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	p.Herdr = cancellingHerdr{h, cancel}
	_ = p.Store.Update(func(st *state.State) error {
		st.PRs["acme/app#7"] = &state.Entry{PaneID: "w1:p1", Snapshot: snap(nil)}
		return nil
	})
	gh.prs["acme/app#7"] = snap(nil)
	_, _ = p.Cycle(ctx, false)
	st, _ := p.Store.Read()
	if _, ok := st.PRs["acme/app#7"]; !ok {
		t.Fatal("a live pane was untracked because the daemon stopped mid-check")
	}
}

func TestTitleOfAPRUntrackedMidCycleIsNotPushed(t *testing.T) {
	p, _, h := setup(t)
	_ = p.Store.Update(func(st *state.State) error {
		st.PRs["acme/app#8"] = &state.Entry{PaneID: "w1:p8", Snapshot: snap(nil)}
		return nil
	})
	p.pushTitles(context.Background(), []title{
		{key: "acme/app#7", pane: "w1:p1", text: "PR #7 · CI ✓"},
		{key: "acme/app#8", pane: "w1:p8", text: "PR #8 · CI ✓"},
		{key: "acme/app#9", pane: "w1:p9", text: "PR #9 · merged", dropped: true},
	})
	want := []string{"title | w1:p8 | PR #8 · CI ✓ | ", "title | w1:p9 | PR #9 · merged | "}
	if got := h.Recorded(); !slices.Equal(got, want) {
		t.Fatalf("calls %q", got)
	}
}

func TestRefreshAllReportsEveryPaneEvenWhenItsFetchFails(t *testing.T) {
	p, gh, h := setup(t)
	pr8 := snap(func(s *github.Snapshot) { s.Number = 8; s.CI = "SUCCESS" })
	pr9 := snap(func(s *github.Snapshot) { s.Number = 9 })
	_ = p.Store.Update(func(st *state.State) error {
		st.PRs["acme/app#8"] = &state.Entry{PaneID: "w1:p8", Snapshot: pr8, PaneTitle: "PR #8 · CI ✓"}
		st.PRs["acme/app#9"] = &state.Entry{PaneID: "w1:p9", Session: "work", Snapshot: pr9, PaneTitle: "PR #9 · CI …"}
		return nil
	})
	gh.prs["acme/app#8"] = pr8
	gh.fail = map[string]bool{"acme/app#9": true}
	if _, err := p.Cycle(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if got := calls(h, "title"); got != 0 {
		t.Fatalf("an unchanged cycle reported %d panes: %q", got, h.Recorded())
	}
	p.RefreshAll = true
	if _, err := p.Cycle(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"title | w1:p8 | PR #8 · CI ✓ | pr=acme/app#8 pr_status=CI ✓",
		"title@work | w1:p9 | PR #9 · CI … | pr=acme/app#9 pr_status=CI …",
	}
	if got := h.Recorded(); !slices.Equal(got, want) {
		t.Fatalf("calls %q", got)
	}
}
