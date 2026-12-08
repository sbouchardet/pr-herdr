package tracking

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/sbouchardet/pr-herdr/internal/diff"
	"github.com/sbouchardet/pr-herdr/internal/github"
	"github.com/sbouchardet/pr-herdr/internal/state"
)

const appConfig = `
[[repos]]
repo = "acme/app"
workspace = "app PRs"
cwd = "/src/app"
agent = "claude"
start_prompt = "Review {url} by {actor}"
`

func newTracking(t *testing.T, cfg string, prs ...*github.Snapshot) (*Tracking, *fakeStore, *fakePanes) {
	t.Helper()
	gh := &fakeGH{prs: map[string]*github.Snapshot{}}
	for _, p := range prs {
		gh.prs[p.Ref()] = p
	}
	store, panes := newStore(), &fakePanes{}
	return &Tracking{Cfg: mustConfig(t, cfg), GH: gh, Store: store, Panes: panes, Log: quietLog()}, store, panes
}

func TestTrackNewTabUsesDestinationAndSendsStartPrompt(t *testing.T) {
	pr := openPR("acme/app", 7)
	tr, store, panes := newTracking(t, appConfig, pr)

	res, err := tr.Track(context.Background(), "acme/app#7", Target{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"open | default | app PRs | acme/app#7 | /src/app",
		"title | default | w1:p1 | " + diff.StatusLine(*pr),
		"agent | default | w1:p1 | app-7 | claude",
		"prompt | default | w1:p1 | Review https://github.com/acme/app/pull/7 by marina",
	}
	if !slices.Equal(panes.calls, want) {
		t.Fatalf("calls:\n%s\nwant:\n%s", strings.Join(panes.calls, "\n"), strings.Join(want, "\n"))
	}
	if res != (TrackResult{
		Location:  Location{Session: "default", Workspace: "app PRs", PaneID: "w1:p1"},
		OpenedTab: true, AgentStarted: true, PromptSent: true,
	}) {
		t.Errorf("result %+v", res)
	}
	e := store.st.PRs["acme/app#7"]
	if e == nil || e.Source != state.SourceDiscovered || e.PaneID != "w1:p1" || e.Session != "default" ||
		e.Workspace != "app PRs" || e.PaneTitle != diff.StatusLine(*pr) || e.Snapshot == nil {
		t.Fatalf("entry %+v", e)
	}
}

func TestTrackNewTabWithoutStartPromptStartsIdleAgent(t *testing.T) {
	tr, _, panes := newTracking(t, "[defaults]\nworkspace = \"PRs\"\nagent = \"claude\"\n", openPR("other/lib", 3))
	if _, err := tr.Track(context.Background(), "other/lib#3", Target{}); err != nil {
		t.Fatal(err)
	}
	if got := panes.kinds(); !slices.Equal(got, []string{"open", "title", "agent"}) {
		t.Fatalf("calls %v", panes.calls)
	}
}

func TestTrackIntoPaneLabelsItStartsTheAgentAndSendsStartPrompt(t *testing.T) {
	pr := openPR("acme/app", 7)
	tr, store, panes := newTracking(t, appConfig, pr)
	panes.infos = map[string]PaneInfo{"w1:p2": {TabPanes: []string{"w1:p2"}}}
	res, err := tr.Track(context.Background(), "acme/app#7", Target{PaneID: "w1:p2", Session: "work"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"title | work | w1:p2 | " + diff.StatusLine(*pr),
		"tablabel | work | w1:p2 | acme/app#7",
		"agent | work | w1:p2 | app-7 | claude",
		"prompt | work | w1:p2 | Review https://github.com/acme/app/pull/7 by marina",
	}
	if !slices.Equal(panes.calls, want) {
		t.Fatalf("calls:\n%s\nwant:\n%s", strings.Join(panes.calls, "\n"), strings.Join(want, "\n"))
	}
	if res != (TrackResult{Location: Location{Session: "work", PaneID: "w1:p2"}, AgentStarted: true, PromptSent: true}) {
		t.Errorf("result %+v", res)
	}
	if e := store.st.PRs["acme/app#7"]; e == nil || e.Source != state.SourceManual || e.PaneID != "w1:p2" {
		t.Fatalf("entry %+v", e)
	}
}

func TestTrackIntoPaneWithAnAgentRunningOnlyPromptsIt(t *testing.T) {
	tr, _, panes := newTracking(t, appConfig, openPR("acme/app", 7))
	panes.infos = map[string]PaneInfo{"w1:p2": {Workspace: "reviews", Agent: "claude", TabPanes: []string{"w1:p2"}}}
	res, err := tr.Track(context.Background(), "acme/app#7", Target{PaneID: "w1:p2"})
	if err != nil {
		t.Fatal(err)
	}
	if got := panes.kinds(); !slices.Equal(got, []string{"title", "tablabel", "prompt"}) {
		t.Fatalf("calls %v", panes.calls)
	}
	if res.AgentStarted || !res.PromptSent {
		t.Errorf("result %+v", res)
	}
}

func TestTrackIntoAPaneSharingItsTabLabelsThePaneAndListsTheTabsPRs(t *testing.T) {
	tr, store, panes := newTracking(t, "", openPR("acme/app", 7))
	store.st.PRs["acme/app#3"] = &state.Entry{PaneID: "w1:p1", Session: "default"}
	store.st.PRs["acme/lib#5"] = &state.Entry{PaneID: "w1:p1", Session: "work"}
	store.st.PRs["acme/lib#8"] = &state.Entry{PaneID: "w2:p1", Session: "default"}
	panes.infos = map[string]PaneInfo{"w1:p2": {TabPanes: []string{"w1:p1", "w1:p2", "w1:p3"}}}
	if _, err := tr.Track(context.Background(), "acme/app#7", Target{PaneID: "w1:p2", Session: "default"}); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"label | default | w1:p2 | acme/app#7",
		"tablabel | default | w1:p2 | acme/app#3, acme/app#7",
	}
	if got := panes.calls[1:]; !slices.Equal(got, want) {
		t.Fatalf("calls:\n%s", strings.Join(panes.calls, "\n"))
	}
}

func TestTrackIntoTheCallersPaneDefersTheAgent(t *testing.T) {
	tr, store, panes := newTracking(t, appConfig, openPR("acme/app", 7))
	panes.infos = map[string]PaneInfo{"w1:p2": {TabPanes: []string{"w1:p2"}}}
	res, err := tr.Track(context.Background(), "acme/app#7", Target{PaneID: "w1:p2", DeferAgent: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := panes.kinds(); !slices.Equal(got, []string{"title", "tablabel"}) {
		t.Fatalf("calls %v", panes.calls)
	}
	if !res.AgentDeferred || res.AgentStarted || res.PromptSent {
		t.Errorf("result %+v", res)
	}
	if e := store.st.PRs["acme/app#7"]; e == nil || e.PaneID != "w1:p2" {
		t.Fatalf("entry %+v", e)
	}
}

func TestTrackDefersNothingWithoutAnAgentConfigured(t *testing.T) {
	tr, _, _ := newTracking(t, "", openPR("acme/app", 7))
	res, err := tr.Track(context.Background(), "acme/app#7", Target{PaneID: "w1:p2", DeferAgent: true})
	if err != nil || res.AgentDeferred {
		t.Fatalf("result %+v, %v", res, err)
	}
}

func TestStartAgentBriefsThePRsPane(t *testing.T) {
	pr := openPR("acme/app", 7)
	tr, store, panes := newTracking(t, appConfig, pr)
	store.st.PRs["acme/app#7"] = &state.Entry{PaneID: "w1:p2", Session: "work", Workspace: "reviews", Snapshot: pr}
	res, err := tr.StartAgent(context.Background(), "acme/app#7", Target{PaneID: "w1:p2", Session: "work"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"agent | work | w1:p2 | app-7 | claude",
		"prompt | work | w1:p2 | Review https://github.com/acme/app/pull/7 by marina",
	}
	if !slices.Equal(panes.calls, want) {
		t.Fatalf("calls:\n%s", strings.Join(panes.calls, "\n"))
	}
	if res != (TrackResult{Location: Location{Session: "work", Workspace: "reviews", PaneID: "w1:p2"}, AgentStarted: true, PromptSent: true}) {
		t.Errorf("result %+v", res)
	}
}

func TestStartAgentRefusesAPRThatLeftThePane(t *testing.T) {
	pr := openPR("acme/app", 7)
	tr, store, panes := newTracking(t, appConfig, pr)
	store.st.PRs["acme/app#7"] = &state.Entry{PaneID: "w3:p1", Session: "default", Snapshot: pr}
	_, err := tr.StartAgent(context.Background(), "acme/app#7", Target{PaneID: "w1:p2", Session: "default"})
	if err == nil || !strings.Contains(err.Error(), "no longer tracked in pane w1:p2") {
		t.Fatalf("got %v", err)
	}
	if len(panes.calls) != 0 {
		t.Fatalf("calls %v", panes.calls)
	}
}

func TestTrackIntoAPaneHerdrCannotDescribeStartsNoAgent(t *testing.T) {
	tr, _, panes := newTracking(t, appConfig, openPR("acme/app", 7))
	panes.failDescribe = true
	res, err := tr.Track(context.Background(), "acme/app#7", Target{PaneID: "w1:p2"})
	if err != nil {
		t.Fatal(err)
	}
	if got := panes.kinds(); !slices.Equal(got, []string{"title", "prompt"}) {
		t.Fatalf("calls %v", panes.calls)
	}
	if res.AgentStarted || !res.PromptSent {
		t.Errorf("result %+v", res)
	}
}

func TestTrackIntoPaneWithoutAgentConfiguredOnlyLabels(t *testing.T) {
	tr, _, panes := newTracking(t, "", openPR("acme/app", 7))
	panes.infos = map[string]PaneInfo{"w1:p2": {TabPanes: []string{"w1:p2"}}}
	if _, err := tr.Track(context.Background(), "acme/app#7", Target{PaneID: "w1:p2"}); err != nil {
		t.Fatal(err)
	}
	if got := panes.kinds(); !slices.Equal(got, []string{"title", "tablabel"}) {
		t.Fatalf("calls %v", panes.calls)
	}
}

func TestTrackAlreadyTrackedReturnsItsLocation(t *testing.T) {
	tr, store, panes := newTracking(t, appConfig, openPR("acme/app", 7))
	store.st.PRs["acme/app#7"] = &state.Entry{PaneID: "w2:p1", Session: "default", Workspace: "app PRs", Source: state.SourceDiscovered}

	res, err := tr.Track(context.Background(), "acme/app#7", Target{})
	if err != nil {
		t.Fatal(err)
	}
	if res != (TrackResult{Location: Location{Session: "default", Workspace: "app PRs", PaneID: "w2:p1"}, AlreadyTracked: true}) {
		t.Errorf("result %+v", res)
	}
	if len(panes.calls) != 0 {
		t.Fatalf("calls %v", panes.calls)
	}
}

func TestTrackAlreadyTrackedIntoPaneRelinks(t *testing.T) {
	tr, store, _ := newTracking(t, appConfig, openPR("acme/app", 7))
	store.st.PRs["acme/app#7"] = &state.Entry{PaneID: "w2:p1", Session: "default", Workspace: "app PRs", Source: state.SourceDiscovered}

	if _, err := tr.Track(context.Background(), "acme/app#7", Target{PaneID: "w9:p1"}); err != nil {
		t.Fatal(err)
	}
	if e := store.st.PRs["acme/app#7"]; e.PaneID != "w9:p1" || e.Workspace != "" || e.Source != state.SourceManual {
		t.Fatalf("entry %+v", e)
	}
}

func TestTrackIntoAPaneTrackingAnotherPROpensATab(t *testing.T) {
	tr, store, panes := newTracking(t, appConfig, openPR("acme/app", 7), openPR("acme/app", 9))
	store.st.PRs["acme/app#7"] = &state.Entry{PaneID: "w1:p2", Session: "default", Source: state.SourceManual}
	res, err := tr.Track(context.Background(), "acme/app#9", Target{PaneID: "w1:p2", Session: "default"})
	if err != nil {
		t.Fatal(err)
	}
	if got := panes.kinds(); !slices.Equal(got, []string{"open", "title", "agent", "prompt"}) {
		t.Fatalf("calls %v", panes.calls)
	}
	if !res.OpenedTab || res.Location.PaneID != "w1:p1" {
		t.Errorf("result %+v", res)
	}
	if e := store.st.PRs["acme/app#7"]; e.PaneID != "w1:p2" {
		t.Fatalf("the other PR moved: %+v", e)
	}
}

func TestTrackIntoAPaneOfAnotherSessionTakesIt(t *testing.T) {
	tr, store, panes := newTracking(t, appConfig, openPR("acme/app", 7), openPR("acme/app", 9))
	store.st.PRs["acme/app#7"] = &state.Entry{PaneID: "w1:p2", Session: "work"}
	if _, err := tr.Track(context.Background(), "acme/app#9", Target{PaneID: "w1:p2", Session: "default"}); err != nil {
		t.Fatal(err)
	}
	if got := panes.kinds(); slices.Contains(got, "open") {
		t.Fatalf("calls %v", panes.calls)
	}
}

func TestTrackIntoABusyPaneOfAPRTrackedElsewhereKeepsItsPane(t *testing.T) {
	tr, store, panes := newTracking(t, appConfig, openPR("acme/app", 7), openPR("acme/app", 9))
	store.st.PRs["acme/app#7"] = &state.Entry{PaneID: "w1:p2", Session: "default"}
	store.st.PRs["acme/app#9"] = &state.Entry{PaneID: "w5:p1", Session: "default", Workspace: "app PRs"}
	res, err := tr.Track(context.Background(), "acme/app#9", Target{PaneID: "w1:p2", Session: "default"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.AlreadyTracked || res.Location.PaneID != "w5:p1" || len(panes.calls) != 0 {
		t.Fatalf("result %+v, calls %v", res, panes.calls)
	}
}

func TestTrackRefusesClosedAndMissing(t *testing.T) {
	merged := openPR("acme/app", 7)
	merged.State = "MERGED"
	tr, store, panes := newTracking(t, appConfig, merged)

	_, err := tr.Track(context.Background(), "acme/app#7", Target{})
	if err == nil || !strings.Contains(err.Error(), "acme/app#7 is merged; only open PRs can be tracked") {
		t.Errorf("merged: %v", err)
	}
	_, err = tr.Track(context.Background(), "acme/app#8", Target{})
	if err == nil || !strings.Contains(err.Error(), "acme/app#8 not found (or no access with your GitHub token)") {
		t.Errorf("missing: %v", err)
	}
	if len(store.st.PRs) != 0 || len(panes.calls) != 0 {
		t.Fatalf("changed something: %v %v", store.st.PRs, panes.calls)
	}
}

func TestTrackWithoutWorkspaceFails(t *testing.T) {
	tr, _, panes := newTracking(t, "", openPR("other/lib", 3))
	_, err := tr.Track(context.Background(), "other/lib#3", Target{})
	if !errors.Is(err, ErrNoWorkspace) {
		t.Fatalf("got %v", err)
	}
	if len(panes.calls) != 0 {
		t.Fatalf("calls %v", panes.calls)
	}
}

func TestTrackFailedOpenSavesNothing(t *testing.T) {
	tr, store, panes := newTracking(t, appConfig, openPR("acme/app", 7))
	panes.failOpen = true
	if _, err := tr.Track(context.Background(), "acme/app#7", Target{}); err == nil {
		t.Fatal("expected an error")
	}
	if len(store.st.PRs) != 0 {
		t.Fatalf("saved %v", store.st.PRs)
	}
}

func TestUntrackKeepsPaneAndMarksTitle(t *testing.T) {
	pr := openPR("acme/app", 7)
	tr, store, panes := newTracking(t, appConfig, pr)
	store.st.PRs["acme/app#7"] = &state.Entry{PaneID: "w1:p2", Session: "default", Snapshot: pr}

	removed, err := tr.Untrack(context.Background(), Selection{Key: "acme/app#7"})
	if err != nil || !slices.Equal(removed, []string{"acme/app#7"}) {
		t.Fatalf("removed %v, %v", removed, err)
	}
	if len(store.st.PRs) != 0 {
		t.Fatalf("still tracked %v", store.st.PRs)
	}
	want := []string{"title | default | w1:p2 | ⊘ untracked · " + diff.StatusLine(*pr)}
	if !slices.Equal(panes.calls, want) {
		t.Fatalf("calls %v", panes.calls)
	}
}

func TestUntrackByPaneRemovesEveryPROfThePane(t *testing.T) {
	tr, store, _ := newTracking(t, appConfig)
	store.st.PRs["b/b#2"] = &state.Entry{PaneID: "w1:p2"}
	store.st.PRs["a/a#1"] = &state.Entry{PaneID: "w1:p2"}
	store.st.PRs["c/c#3"] = &state.Entry{PaneID: "w5:p1"}

	removed, err := tr.Untrack(context.Background(), Selection{PaneID: "w1:p2"})
	if err != nil || !slices.Equal(removed, []string{"a/a#1", "b/b#2"}) {
		t.Fatalf("removed %v, %v", removed, err)
	}
	if _, ok := store.st.PRs["c/c#3"]; !ok || len(store.st.PRs) != 1 {
		t.Fatalf("left %v", store.st.PRs)
	}
}

func TestUntrackWhenPaneIsGoneStillRemoves(t *testing.T) {
	pr := openPR("acme/app", 7)
	tr, store, panes := newTracking(t, appConfig, pr)
	panes.failTitle = true
	store.st.PRs["acme/app#7"] = &state.Entry{PaneID: "w1:p2", Snapshot: pr}

	removed, err := tr.Untrack(context.Background(), Selection{Key: "acme/app#7"})
	if err != nil || len(removed) != 1 || len(store.st.PRs) != 0 {
		t.Fatalf("removed %v, %v, left %v", removed, err, store.st.PRs)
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

func TestUntrackByPaneKeepsOtherSessions(t *testing.T) {
	tr, store, _ := newTracking(t, appConfig)
	store.st.PRs["a/a#1"] = &state.Entry{PaneID: "w1:p1", Session: "default"}
	store.st.PRs["b/b#2"] = &state.Entry{PaneID: "w1:p1"}
	store.st.PRs["c/c#3"] = &state.Entry{PaneID: "w1:p1", Session: "work"}

	removed, err := tr.Untrack(context.Background(), Selection{PaneID: "w1:p1"})
	if err != nil || !slices.Equal(removed, []string{"a/a#1", "b/b#2"}) {
		t.Fatalf("removed %v, %v", removed, err)
	}
	removed, err = tr.Untrack(context.Background(), Selection{PaneID: "w1:p1", Session: "work"})
	if err != nil || !slices.Equal(removed, []string{"c/c#3"}) {
		t.Fatalf("removed %v, %v", removed, err)
	}
}

func TestTrackStoresTheCanonicalKey(t *testing.T) {
	tr, store, panes := newTracking(t, appConfig, openPR("acme/app", 7))
	if _, err := tr.Track(context.Background(), "acme/app#7", Target{}); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.Track(context.Background(), "Acme/App#7", Target{}); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.Track(context.Background(), "ACME/app#7", Target{PaneID: "w9:p9", Session: "default"}); err != nil {
		t.Fatal(err)
	}
	if n := slices.Index(panes.kinds(), "open"); n < 0 || slices.Index(panes.kinds()[n+1:], "open") >= 0 {
		t.Errorf("calls %v", panes.calls)
	}
	if e := store.st.PRs["acme/app#7"]; len(store.st.PRs) != 1 || e == nil || e.PaneID != "w9:p9" {
		t.Fatalf("entries %v", store.st.PRs)
	}
}

func TestTrackKeepsALinkMadeWhileTheTabOpened(t *testing.T) {
	pr := openPR("acme/app", 7)
	tr, store, panes := newTracking(t, appConfig, pr)
	panes.onOpen = func() {
		_ = store.Update(func(st *state.State) error {
			st.PRs["acme/app#7"] = &state.Entry{PaneID: "w5:p5", Session: "work", Snapshot: pr}
			return nil
		})
	}
	res, err := tr.Track(context.Background(), "acme/app#7", Target{})
	if err != nil {
		t.Fatal(err)
	}
	if e := store.st.PRs["acme/app#7"]; e.PaneID != "w5:p5" || e.Session != "work" {
		t.Fatalf("entry %+v", e)
	}
	if res != (TrackResult{Location: Location{Session: "work", PaneID: "w5:p5"}, AlreadyTracked: true}) {
		t.Errorf("result %+v", res)
	}
	want := []string{
		"open | default | app PRs | acme/app#7 | /src/app",
		"title | default | w1:p1 | " + UntrackedTitlePrefix + diff.StatusLine(*pr),
	}
	if !slices.Equal(panes.calls, want) {
		t.Fatalf("calls:\n%s", strings.Join(panes.calls, "\n"))
	}
}

func TestTrackNamesTheTabWhenSavingFails(t *testing.T) {
	pr := openPR("acme/app", 7)
	tr, store, panes := newTracking(t, appConfig, pr)
	store.failUpdate = true
	_, err := tr.Track(context.Background(), "acme/app#7", Target{})
	if err == nil || !strings.Contains(err.Error(), "opened w1:p1 but saving the state failed") {
		t.Fatalf("got %v", err)
	}
	want := []string{
		"open | default | app PRs | acme/app#7 | /src/app",
		"title | default | w1:p1 | " + UntrackedTitlePrefix + diff.StatusLine(*pr),
	}
	if !slices.Equal(panes.calls, want) {
		t.Fatalf("calls:\n%s", strings.Join(panes.calls, "\n"))
	}
}

func TestRelinkRetitlesTheOldPane(t *testing.T) {
	pr := openPR("acme/app", 7)
	tr, store, panes := newTracking(t, appConfig, pr)
	store.st.PRs["acme/app#7"] = &state.Entry{PaneID: "w1:p1", Session: "work", Snapshot: pr}
	if _, err := tr.Track(context.Background(), "acme/app#7", Target{PaneID: "w3:p2", Session: "default"}); err != nil {
		t.Fatal(err)
	}
	line := diff.StatusLine(*pr)
	want := []string{
		"title | default | w3:p2 | " + line,
		"title | work | w1:p1 | " + UntrackedTitlePrefix + line,
		"agent | default | w3:p2 | app-7 | claude",
		"prompt | default | w3:p2 | Review https://github.com/acme/app/pull/7 by marina",
	}
	if !slices.Equal(panes.calls, want) {
		t.Fatalf("calls:\n%s", strings.Join(panes.calls, "\n"))
	}
}

func TestRelinkToTheSamePaneOnlyRefreshesItsTitle(t *testing.T) {
	pr := openPR("acme/app", 7)
	tr, store, panes := newTracking(t, appConfig, pr)
	store.st.PRs["acme/app#7"] = &state.Entry{PaneID: "w1:p1", Session: "default", Snapshot: pr}
	if _, err := tr.Track(context.Background(), "acme/app#7", Target{PaneID: "w1:p1", Session: "default"}); err != nil {
		t.Fatal(err)
	}
	if got := panes.kinds(); !slices.Equal(got, []string{"title"}) {
		t.Fatalf("calls %v", panes.calls)
	}
}

func TestTrackIntoPaneRecordsItsWorkspace(t *testing.T) {
	tr, store, panes := newTracking(t, appConfig, openPR("acme/app", 7))
	panes.infos = map[string]PaneInfo{"w1:p2": {Workspace: "reviews"}}
	res, err := tr.Track(context.Background(), "acme/app#7", Target{PaneID: "w1:p2", Session: "default"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Location != (Location{Session: "default", Workspace: "reviews", PaneID: "w1:p2"}) {
		t.Errorf("location %+v", res.Location)
	}
	if e := store.st.PRs["acme/app#7"]; e.Workspace != "reviews" {
		t.Fatalf("entry %+v", e)
	}
}

func TestAgentFailureKeepsThePRTracked(t *testing.T) {
	tr, store, panes := newTracking(t, appConfig, openPR("acme/app", 7))
	panes.failAgent = true
	res, err := tr.Track(context.Background(), "acme/app#7", Target{})
	if err == nil || !strings.Contains(err.Error(), "starting claude failed") {
		t.Fatalf("got %v", err)
	}
	if res != (TrackResult{Location: Location{Session: "default", Workspace: "app PRs", PaneID: "w1:p1"}, OpenedTab: true}) {
		t.Errorf("result %+v", res)
	}
	if got := panes.kinds(); !slices.Equal(got, []string{"open", "title", "agent"}) {
		t.Errorf("calls %v", panes.calls)
	}
	if e := store.st.PRs["acme/app#7"]; e == nil || e.PaneID != "w1:p1" {
		t.Fatalf("entry %+v", e)
	}
}

func TestPromptFailureReportsTheStartedAgent(t *testing.T) {
	tr, _, panes := newTracking(t, appConfig, openPR("acme/app", 7))
	panes.failPrompt = true
	res, err := tr.Track(context.Background(), "acme/app#7", Target{})
	if err == nil || !strings.Contains(err.Error(), "sending start_prompt failed") {
		t.Fatalf("got %v", err)
	}
	if !res.OpenedTab || !res.AgentStarted || res.PromptSent || res.Location.PaneID != "w1:p1" {
		t.Errorf("result %+v", res)
	}
}

func TestTrackIntoPaneStillStartsTheAgentWhenLabellingFails(t *testing.T) {
	tr, _, panes := newTracking(t, appConfig, openPR("acme/app", 7))
	panes.failLabel = true
	panes.infos = map[string]PaneInfo{"w1:p2": {TabPanes: []string{"w1:p2", "w1:p3"}}}
	res, err := tr.Track(context.Background(), "acme/app#7", Target{PaneID: "w1:p2"})
	if err != nil {
		t.Fatal(err)
	}
	if got := panes.kinds(); !slices.Equal(got, []string{"title", "label", "tablabel", "agent", "prompt"}) {
		t.Fatalf("calls %v", panes.calls)
	}
	if !res.AgentStarted || !res.PromptSent {
		t.Errorf("result %+v", res)
	}
}

func TestTrackIntoPaneAgentFailureKeepsThePRInThePane(t *testing.T) {
	tr, store, panes := newTracking(t, appConfig, openPR("acme/app", 7))
	panes.failAgent = true
	res, err := tr.Track(context.Background(), "acme/app#7", Target{PaneID: "w1:p2", Session: "work"})
	if err == nil || !strings.Contains(err.Error(), "starting claude failed") {
		t.Fatalf("got %v", err)
	}
	if res != (TrackResult{Location: Location{Session: "work", PaneID: "w1:p2"}}) {
		t.Errorf("result %+v", res)
	}
	if e := store.st.PRs["acme/app#7"]; e == nil || e.PaneID != "w1:p2" || e.Session != "work" || e.Source != state.SourceManual {
		t.Fatalf("entry %+v", e)
	}
}

func TestTrackIntoPanePromptFailureToARunningAgentIsReported(t *testing.T) {
	tr, store, panes := newTracking(t, appConfig, openPR("acme/app", 7))
	panes.infos = map[string]PaneInfo{"w1:p2": {Workspace: "reviews", Agent: "claude"}}
	panes.failPrompt = true
	res, err := tr.Track(context.Background(), "acme/app#7", Target{PaneID: "w1:p2"})
	if err == nil || !strings.Contains(err.Error(), "sending start_prompt failed") {
		t.Fatalf("got %v", err)
	}
	if res.AgentStarted || res.PromptSent || res.Location.PaneID != "w1:p2" {
		t.Errorf("result %+v", res)
	}
	if e := store.st.PRs["acme/app#7"]; e == nil || e.PaneID != "w1:p2" {
		t.Fatalf("entry %+v", e)
	}
}

func TestLocationString(t *testing.T) {
	for _, c := range []struct {
		loc  Location
		want string
	}{
		{Location{PaneID: "w1:p1"}, "w1:p1"},
		{Location{Session: "default", Workspace: "PRs", PaneID: "w1:p1"}, "PRs · w1:p1"},
		{Location{Session: "work", Workspace: "PRs", PaneID: "w1:p1"}, "work/PRs · w1:p1"},
		{Location{Session: "work", PaneID: "w1:p1"}, "work/w1:p1"},
	} {
		if got := c.loc.String(); got != c.want {
			t.Errorf("%+v: got %q, want %q", c.loc, got, c.want)
		}
	}
}
