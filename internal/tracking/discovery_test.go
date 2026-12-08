package tracking

import (
	"context"
	"slices"
	"testing"

	"github.com/sbouchardet/pr-herdr/internal/config"
	"github.com/sbouchardet/pr-herdr/internal/github"
	"github.com/sbouchardet/pr-herdr/internal/state"
)

const discoverConfig = `
[discover]
queries = ["review-requested:@me", "author:@me"]

[defaults]
workspace = "PRs"
agent = "claude"

[[repos]]
repo = "acme/app"
workspace = "app PRs"
start_prompt = "Review {repo}#{number} by {actor}"
`

func newDiscovery(t *testing.T, searches map[string][]string, prs ...*github.Snapshot) (*Discovery, *fakeGH, *fakeStore) {
	t.Helper()
	gh := &fakeGH{prs: map[string]*github.Snapshot{}, searches: searches, failQuery: map[string]bool{}}
	for _, p := range prs {
		gh.prs[p.Ref()] = p
	}
	store := newStore()
	return &Discovery{Cfg: mustConfig(t, discoverConfig), GH: gh, Store: store}, gh, store
}

func keysOf(s []Suggestion) []string {
	var out []string
	for _, x := range s {
		out = append(out, x.Key+"@"+x.Query)
	}
	return out
}

func TestSuggestDedupesByFirstQuery(t *testing.T) {
	d, _, _ := newDiscovery(t, map[string][]string{
		"review-requested:@me": {"acme/app#7", "other/lib#3"},
		"author:@me":           {"acme/app#9", "acme/app#7"},
	}, openPR("acme/app", 7), openPR("other/lib", 3), openPR("acme/app", 9))

	got, err := d.Suggest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"acme/app#7@review-requested:@me", "other/lib#3@review-requested:@me", "acme/app#9@author:@me"}
	if !slices.Equal(keysOf(got), want) {
		t.Fatalf("got %v, want %v", keysOf(got), want)
	}
}

func TestSuggestMarksTrackedWithLocation(t *testing.T) {
	d, _, store := newDiscovery(t, map[string][]string{"review-requested:@me": {"acme/app#7", "other/lib#3"}},
		openPR("acme/app", 7), openPR("other/lib", 3))
	store.st.PRs["acme/app#7"] = &state.Entry{PaneID: "w2:p1", Session: "default", Workspace: "app PRs"}

	got, err := d.Suggest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Tracked == nil || *got[0].Tracked != (Location{Session: "default", Workspace: "app PRs", PaneID: "w2:p1"}) {
		t.Errorf("tracked: %+v", got[0].Tracked)
	}
	if got[1].Tracked != nil {
		t.Errorf("untracked PR marked: %+v", got[1].Tracked)
	}
}

func TestSuggestRendersStartPromptPerPR(t *testing.T) {
	d, _, _ := newDiscovery(t, map[string][]string{"review-requested:@me": {"acme/app#7", "other/lib#3"}},
		openPR("acme/app", 7), openPR("other/lib", 3))

	got, err := d.Suggest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if dest := got[0].Destination; dest.Workspace != "app PRs" || dest.StartPrompt != "Review acme/app#7 by marina" {
		t.Errorf("acme/app destination %+v", dest)
	}
	if dest := got[1].Destination; dest.Workspace != "PRs" || dest.Source != config.SourceDefaults || dest.StartPrompt != "" {
		t.Errorf("other/lib destination %+v", dest)
	}
}

func TestSuggestKeepsAnsweredSearchesWhenOneFails(t *testing.T) {
	d, gh, _ := newDiscovery(t, map[string][]string{"author:@me": {"acme/app#9"}}, openPR("acme/app", 9))
	gh.failQuery["review-requested:@me"] = true

	got, err := d.Suggest(context.Background())
	if err == nil {
		t.Fatal("expected the failed search in the error")
	}
	if !slices.Equal(keysOf(got), []string{"acme/app#9@author:@me"}) {
		t.Fatalf("got %v", keysOf(got))
	}
}

func TestSuggestFailsWhenEverySearchFails(t *testing.T) {
	d, gh, _ := newDiscovery(t, nil)
	gh.failQuery["review-requested:@me"], gh.failQuery["author:@me"] = true, true

	got, err := d.Suggest(context.Background())
	if err == nil || got != nil {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestSuggestSkipsMissingPR(t *testing.T) {
	d, _, _ := newDiscovery(t, map[string][]string{"author:@me": {"gone/repo#1", "acme/app#9"}}, openPR("acme/app", 9))

	got, err := d.Suggest(context.Background())
	if err != nil || !slices.Equal(keysOf(got), []string{"acme/app#9@author:@me"}) {
		t.Fatalf("got %v, %v", keysOf(got), err)
	}
}

func TestSuggestSkipsClosedPR(t *testing.T) {
	merged := openPR("acme/app", 5)
	merged.State = "MERGED"
	d, _, _ := newDiscovery(t, map[string][]string{"author:@me": {"acme/app#5", "acme/app#7"}}, merged, openPR("acme/app", 7))
	got, err := d.Suggest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(keysOf(got), []string{"acme/app#7@author:@me"}) {
		t.Fatalf("got %v", keysOf(got))
	}
}

func TestSuggestSummarizesFetchFailures(t *testing.T) {
	d, gh, _ := newDiscovery(t, map[string][]string{"author:@me": {"acme/app#7", "acme/app#8", "acme/app#9"}},
		openPR("acme/app", 7), openPR("acme/app", 8), openPR("acme/app", 9))
	gh.failFetch = map[string]bool{"acme/app#7": true, "acme/app#9": true}
	got, err := d.Suggest(context.Background())
	if err == nil || err.Error() != "2 PRs failed to load: fetch acme/app#7: GitHub HTTP 502: bad gateway" {
		t.Fatalf("got %v", err)
	}
	if !slices.Equal(keysOf(got), []string{"acme/app#8@author:@me"}) {
		t.Fatalf("got %v", keysOf(got))
	}
}

func TestSuggestPreviewNamesTheNewPane(t *testing.T) {
	d, _, _ := newDiscovery(t, map[string][]string{"author:@me": {"acme/app#7"}}, openPR("acme/app", 7))
	d.Cfg = mustConfig(t, "[discover]\nqueries = [\"author:@me\"]\n[defaults]\nworkspace = \"PRs\"\nagent = \"claude\"\nstart_prompt = \"You are in {pane}: review {repo}#{number}\"\n")
	got, err := d.Suggest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if p := got[0].Destination.StartPrompt; p != "You are in <new pane>: review acme/app#7" {
		t.Fatalf("preview %q", p)
	}
}
