package notify

import (
	"context"
	"slices"
	"testing"

	"github.com/sbouchardet/pr-herdr/internal/diff"
	"github.com/sbouchardet/pr-herdr/internal/herdr/herdrtest"
)

func TestBuildHerdr(t *testing.T) {
	h := &herdrtest.Fake{}
	ns, err := Build([]string{"herdr", "herdr"}, Deps{Herdr: h})
	if err != nil {
		t.Fatal(err)
	}
	if len(ns) != 1 || ns["herdr"].Name() != "herdr" {
		t.Fatalf("got %v", ns)
	}
	err = ns["herdr"].Notify(context.Background(), Notification{Title: "t", Body: "b", Event: diff.Event{Kind: "pr.merged"}})
	if err != nil || !slices.Equal(h.Recorded(), []string{"notify | t | b"}) {
		t.Fatalf("err=%v calls=%v", err, h.Recorded())
	}
}

func TestBuildUnknown(t *testing.T) {
	if _, err := Build([]string{"slack"}, Deps{}); err == nil {
		t.Fatal("expected error for unknown notifier")
	}
}

func TestHerdrNeedsClient(t *testing.T) {
	if _, err := Build([]string{"herdr"}, Deps{}); err == nil {
		t.Fatal("expected error without a herdr client")
	}
}
