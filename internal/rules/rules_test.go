package rules

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/sbouchardet/pr-herdr/internal/config"
	"github.com/sbouchardet/pr-herdr/internal/diff"
	"github.com/sbouchardet/pr-herdr/internal/github"
	"github.com/sbouchardet/pr-herdr/internal/herdr/herdrtest"
	"github.com/sbouchardet/pr-herdr/internal/notify"
)

var (
	ev   = diff.Event{Kind: "review.approved", Key: "acme/app#7", Summary: "eve approved acme/app#7", Actor: "eve"}
	snap = github.Snapshot{Repo: "acme/app", Number: 7, Title: "Add thing", URL: "https://x/7"}
)

func cfg(t *testing.T, data string) *config.Config {
	t.Helper()
	c, err := config.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

const ruleSet = `
[[rules]]
on = "*"
only_linked = true

[[rules]]
on = "review.*"
action = "prompt"
template = "{actor} on {repo}#{number} {missing}"

[[rules]]
on = "ci.failed"
action = "run"
template = "make test"

[[rules]]
on = "review.approved"
notifiers = ["custom"]
`

func kinds(as []Action) []string {
	var out []string
	for _, a := range as {
		out = append(out, a.Kind)
	}
	return out
}

func TestPlanLinked(t *testing.T) {
	as := Plan(cfg(t, ruleSet), ev, snap, "w1:p1", "")
	if !slices.Equal(kinds(as), []string{"notify", "prompt", "notify"}) {
		t.Fatalf("got %v", kinds(as))
	}
	if as[1].Text != "eve on acme/app#7 " {
		t.Errorf("template: %q", as[1].Text)
	}
	if !slices.Equal(as[0].Notifiers, []string{"herdr"}) || !slices.Equal(as[2].Notifiers, []string{"custom"}) {
		t.Errorf("notifiers: %v / %v", as[0].Notifiers, as[2].Notifiers)
	}
}

func TestPlanUnlinkedSkipsPaneActions(t *testing.T) {
	as := Plan(cfg(t, ruleSet), ev, snap, "", "")
	if !slices.Equal(kinds(as), []string{"notify"}) || as[0].Notifiers[0] != "custom" {
		t.Fatalf("got %+v", as)
	}
}

type recNotifier struct {
	name string
	fail bool
	got  []notify.Notification
}

func (r *recNotifier) Name() string { return r.name }
func (r *recNotifier) Notify(_ context.Context, n notify.Notification) error {
	r.got = append(r.got, n)
	if r.fail {
		return errors.New("boom")
	}
	return nil
}

func TestExecuteNotifyIsolatesFailures(t *testing.T) {
	bad, good := &recNotifier{name: "bad", fail: true}, &recNotifier{name: "good"}
	x := &Executor{Notifiers: map[string]notify.Notifier{"bad": bad, "good": good}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	a := Action{Kind: "notify", Event: ev, Text: "hi", Notifiers: []string{"bad", "good"}}
	x.Execute(context.Background(), &a, snap)
	if len(good.got) != 1 || good.got[0].Title != "hi" || !strings.Contains(good.got[0].Body, snap.URL) {
		t.Fatalf("good notifier got %+v", good.got)
	}
	if !strings.Contains(a.Error, "bad: boom") {
		t.Fatalf("error not recorded: %q", a.Error)
	}
}

func TestExecutePromptFallsBackToNotify(t *testing.T) {
	h := &herdrtest.Fake{FailPrompt: true}
	n := &recNotifier{name: "herdr"}
	x := &Executor{Notifiers: map[string]notify.Notifier{"herdr": n}, DefaultNotifiers: []string{"herdr"}, Herdr: h, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	a := Action{Kind: "prompt", Event: ev, PaneID: "w1:p1", Text: "fix it"}
	x.Execute(context.Background(), &a, snap)
	if a.Error == "" || len(n.got) != 1 || !strings.Contains(n.got[0].Title, "w1:p1") {
		t.Fatalf("fallback missing: err=%q notified=%+v", a.Error, n.got)
	}
}
