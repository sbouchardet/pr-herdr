package diff

import (
	"maps"
	"slices"
	"testing"

	"github.com/sbouchardet/pr-herdr/internal/github"
)

func snap(mod func(*github.Snapshot)) github.Snapshot {
	s := github.Snapshot{
		Repo: "acme/app", Number: 7, Title: "Add thing", URL: "https://github.com/acme/app/pull/7",
		State: "OPEN", Mergeable: "MERGEABLE", HeadSHA: "aaa", CI: "PENDING",
		ReviewRequests: []string{}, Reviews: []github.Review{},
	}
	if mod != nil {
		mod(&s)
	}
	return s
}

func kinds(old *github.Snapshot, new github.Snapshot) []string {
	var out []string
	for _, e := range Diff("acme/app#7", old, new) {
		out = append(out, e.Kind)
	}
	return out
}

func ptr(s github.Snapshot) *github.Snapshot { return &s }

func TestDiff(t *testing.T) {
	reviewed := []github.Review{{ID: "r1", State: "COMMENTED", Author: "bob"}}
	tests := []struct {
		name string
		old  *github.Snapshot
		new  github.Snapshot
		want []string
	}{
		{"first snapshot is a baseline", nil, snap(func(s *github.Snapshot) { s.CI = "FAILURE" }), nil},
		{"no change", ptr(snap(nil)), snap(nil), nil},
		{
			"new reviews only",
			ptr(snap(func(s *github.Snapshot) { s.Reviews = reviewed })),
			snap(func(s *github.Snapshot) {
				s.Reviews = append(append([]github.Review{}, reviewed...),
					github.Review{ID: "r2", State: "CHANGES_REQUESTED", Author: "bob"},
					github.Review{ID: "r3", State: "APPROVED", Author: "eve"})
			}),
			[]string{"review.changes_requested", "review.approved"},
		},
		{
			"comments, push, ci, conflict",
			ptr(snap(nil)),
			snap(func(s *github.Snapshot) {
				s.CommentCount, s.HeadSHA, s.CI, s.Mergeable = 2, "bbb", "FAILURE", "CONFLICTING"
			}),
			[]string{"comment.added", "pr.pushed", "ci.failed", "pr.conflict"},
		},
		{"ci back to pending is silent", ptr(snap(func(s *github.Snapshot) { s.CI = "SUCCESS" })), snap(nil), nil},
		{
			"review requested and merged",
			ptr(snap(nil)),
			snap(func(s *github.Snapshot) { s.ReviewRequests, s.State = []string{"eve"}, "MERGED" }),
			[]string{"review.requested", "pr.merged"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := kinds(tt.old, tt.new); !slices.Equal(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestDiffActor(t *testing.T) {
	old := snap(nil)
	ev := Diff("acme/app#7", &old, snap(func(s *github.Snapshot) {
		s.Reviews = []github.Review{{ID: "r1", State: "APPROVED", Author: "eve"}}
	}))
	if len(ev) != 1 || ev[0].Actor != "eve" || ev[0].Summary != "eve approved acme/app#7" {
		t.Fatalf("unexpected events %+v", ev)
	}
}

func TestRenderFillsKnownPlaceholdersAndBlanksUnknown(t *testing.T) {
	snap := github.Snapshot{Repo: "acme/app", Number: 7, Title: "Fix", URL: "https://github.com/acme/app/pull/7"}
	vars := Vars(Event{Kind: "ci.failed", Key: "acme/app#7", Actor: "marina"}, snap, "w1:p2")
	got := Render("{actor} on {repo}#{number} ({url}) in {pane}{nope}", "fallback", vars)
	if want := "marina on acme/app#7 (https://github.com/acme/app/pull/7) in w1:p2"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got := Render("", "fallback", vars); got != "fallback" {
		t.Fatalf("empty template: got %q", got)
	}
}

func TestStatusLineAndPaneTokens(t *testing.T) {
	cases := []struct {
		snap       github.Snapshot
		line, stat string
	}{
		{github.Snapshot{Repo: "acme/app", Number: 7, State: "OPEN"}, "PR #7", ""},
		{github.Snapshot{Repo: "acme/app", Number: 7, State: "OPEN", Draft: true, ReviewDecision: "CHANGES_REQUESTED", CI: "FAILURE", Mergeable: "CONFLICTING"},
			"PR #7 · draft · changes requested · CI ✗ · conflict", "draft · changes requested · CI ✗ · conflict"},
		{github.Snapshot{Repo: "acme/app", Number: 7, State: "MERGED", CI: "SUCCESS"}, "PR #7 · merged", "merged"},
	}
	for _, c := range cases {
		if got := StatusLine(c.snap); got != c.line {
			t.Errorf("StatusLine = %q, want %q", got, c.line)
		}
		want := map[string]string{"pr": "acme/app#7", "pr_status": c.stat}
		if got := PaneTokens(c.snap); !maps.Equal(got, want) {
			t.Errorf("PaneTokens = %q, want %q", got, want)
		}
	}
	if got := UntrackedTokens(); !maps.Equal(got, map[string]string{"pr": "", "pr_status": ""}) {
		t.Errorf("UntrackedTokens = %q", got)
	}
}
