package herdr_test

import (
	"context"
	"slices"
	"testing"

	"github.com/sbouchardet/pr-herdr/internal/herdr"
	"github.com/sbouchardet/pr-herdr/internal/herdr/herdrtest"
)

func TestPanesTargetsTheSession(t *testing.T) {
	fake := &herdrtest.Fake{}
	p := herdr.Panes{Client: fake}
	ctx := context.Background()
	pane, err := p.OpenTab(ctx, "work", "app PRs", "acme/app#7", "/src")
	if err != nil {
		t.Fatal(err)
	}
	_ = p.SetTitle(ctx, "work", pane, "PR #7")
	_ = p.LabelPane(ctx, "work", pane, "acme/app#7")
	_ = p.LabelTab(ctx, "work", pane, "acme/app#7")
	_ = p.StartAgent(ctx, "", pane, "app-7", "claude")
	_ = p.PromptAgent(ctx, "work", pane, "Review it")
	want := []string{
		"open@work | app PRs | acme/app#7 | /src",
		"title@work | t1:p1 | PR #7",
		"label@work | t1:p1 | acme/app#7",
		"tablabel@work | t1:p1 | acme/app#7",
		"agent | t1:p1 | app-7 | claude",
		"prompt@work | t1:p1 | Review it",
	}
	if got := fake.Recorded(); !slices.Equal(got, want) {
		t.Fatalf("got %q", got)
	}
}
