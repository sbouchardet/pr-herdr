package tui

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/sbouchardet/pr-herdr/internal/config"
	"github.com/sbouchardet/pr-herdr/internal/github"
	"github.com/sbouchardet/pr-herdr/internal/tracking"
)

type fakeTracker struct {
	tracked []string
	fail    map[string]error
	results map[string]tracking.TrackResult
}

func (f *fakeTracker) Track(_ context.Context, key string, to tracking.Target) (tracking.TrackResult, error) {
	if to != (tracking.Target{}) {
		return tracking.TrackResult{}, errors.New("discover must track into a new tab")
	}
	f.tracked = append(f.tracked, key)
	res, ok := f.results[key]
	if !ok {
		res = tracking.TrackResult{
			Location:  tracking.Location{Session: "default", Workspace: "PRs", PaneID: "w9:p1"},
			OpenedTab: true, AgentStarted: true,
		}
	}
	if err := f.fail[key]; err != nil {
		return res, err
	}
	return res, nil
}

type fakeDiscoverer struct{}

func (fakeDiscoverer) Suggest(context.Context) ([]tracking.Suggestion, error) { return nil, nil }

func suggestion(repo string, number int, title string, tracked *tracking.Location) tracking.Suggestion {
	return tracking.Suggestion{
		Key:         (&github.Snapshot{Repo: repo, Number: number}).Ref(),
		Query:       "review-requested:@me",
		Snapshot:    github.Snapshot{Repo: repo, Number: number, Title: title, State: "OPEN", Author: "marina"},
		Tracked:     tracked,
		Destination: config.Destination{Session: "default", Workspace: "PRs", Agent: "claude", Source: config.SourceDefaults},
	}
}

func loaded(t *testing.T, tr *fakeTracker, items ...tracking.Suggestion) model {
	t.Helper()
	m := newModel(context.Background(), fakeDiscoverer{}, tr)
	next, _ := m.Update(loadedMsg{items: items})
	return next.(model)
}

func press(m model, keys ...string) (model, tea.Cmd) {
	var cmd tea.Cmd
	for _, k := range keys {
		var msg tea.KeyMsg
		switch k {
		case "enter":
			msg = tea.KeyMsg{Type: tea.KeyEnter}
		case "esc":
			msg = tea.KeyMsg{Type: tea.KeyEsc}
		case "down":
			msg = tea.KeyMsg{Type: tea.KeyDown}
		case "space":
			msg = tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
		default:
			msg = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
		}
		next, c := m.Update(msg)
		m, cmd = next.(model), c
	}
	return m, cmd
}

// drain runs the tracking commands until none is left.
func drain(t *testing.T, m model, cmd tea.Cmd) model {
	t.Helper()
	for range 20 {
		if cmd == nil {
			return m
		}
		msg := cmd()
		if _, ok := msg.(trackedMsg); !ok {
			return m
		}
		next, c := m.Update(msg)
		m, cmd = next.(model), c
	}
	t.Fatal("tracking never finished")
	return m
}

func TestSpaceOnTrackedRowIsRefused(t *testing.T) {
	loc := &tracking.Location{Session: "default", Workspace: "app PRs", PaneID: "w2:p1"}
	m := loaded(t, &fakeTracker{}, suggestion("acme/app", 7, "Fix", loc))

	m, _ = press(m, "space")
	if m.marked["acme/app#7"] {
		t.Fatal("a tracked PR was checked")
	}
	if !strings.Contains(m.flash, "already tracked in app PRs · w2:p1") {
		t.Fatalf("flash %q", m.flash)
	}
}

func TestEnterWithoutMarksFlashes(t *testing.T) {
	m := loaded(t, &fakeTracker{}, suggestion("acme/app", 7, "Fix", nil))
	m, _ = press(m, "enter")
	if m.phase != phaseList || !strings.Contains(m.flash, "space") {
		t.Fatalf("phase %v, flash %q", m.phase, m.flash)
	}
}

func TestConfirmTracksEachCheckedPR(t *testing.T) {
	tr := &fakeTracker{}
	m := loaded(t, tr,
		suggestion("acme/app", 7, "Fix", nil),
		suggestion("acme/app", 8, "Skip me", nil),
		suggestion("other/lib", 3, "Bump", nil),
	)
	m, _ = press(m, "space", "down", "space")
	if m.phase != phaseList || len(m.marked) != 2 {
		t.Fatalf("marked %v", m.marked)
	}
	m, _ = press(m, "enter")
	if m.phase != phaseConfirm {
		t.Fatalf("phase %v", m.phase)
	}
	m, cmd := press(m, "enter")
	m = drain(t, m, cmd)
	if !slices.Equal(tr.tracked, []string{"acme/app#7", "other/lib#3"}) {
		t.Fatalf("tracked %v", tr.tracked)
	}
	if m.phase != phaseDone {
		t.Fatalf("phase %v", m.phase)
	}
}

func TestFailedTrackShowsErrorAndOthersContinue(t *testing.T) {
	tr := &fakeTracker{
		fail:    map[string]error{"acme/app#7": errors.New("acme/app#7 is merged; only open PRs can be tracked")},
		results: map[string]tracking.TrackResult{"acme/app#7": {}},
	}
	m := loaded(t, tr, suggestion("acme/app", 7, "Fix", nil), suggestion("other/lib", 3, "Bump", nil))
	m, _ = press(m, "a", "enter")
	m, cmd := press(m, "enter")
	m = drain(t, m, cmd)
	if !slices.Equal(tr.tracked, []string{"acme/app#7", "other/lib#3"}) {
		t.Fatalf("tracked %v", tr.tracked)
	}
	view := m.View()
	if !strings.Contains(view, "acme/app#7 is merged") || !strings.Contains(view, "1 tracked") || !strings.Contains(view, "1 failed") {
		t.Fatalf("view:\n%s", view)
	}
}

func TestFilterNarrowsRows(t *testing.T) {
	m := loaded(t, &fakeTracker{}, suggestion("acme/app", 7, "Fix login", nil), suggestion("other/lib", 3, "Bump deps", nil))
	m, _ = press(m, "/", "b", "u", "m", "p", "enter")
	visible := m.visible()
	if len(visible) != 1 || visible[0].Key != "other/lib#3" {
		t.Fatalf("visible %v", visible)
	}
	m, _ = press(m, "space")
	if !m.marked["other/lib#3"] {
		t.Fatal("space checked the wrong row after filtering")
	}
}

func TestFilterBackspaceRemovesAWholeAccentedLetter(t *testing.T) {
	m := loaded(t, &fakeTracker{}, suggestion("acme/app", 7, "Ação", nil))
	m, _ = press(m, "/", "a", "ç")
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	if got := next.(model).filter; got != "a" {
		t.Fatalf("filter %q", got)
	}
}

func TestNarrowPopupFitsTheScreen(t *testing.T) {
	m := loaded(t, &fakeTracker{}, suggestion("acme/longer-name", 7, "A title long enough to need cutting", nil))
	next, _ := m.Update(tea.WindowSizeMsg{Width: 70, Height: 20})
	view := next.(model).View()
	lines := strings.Split(view, "\n")
	if len(lines) > 20 {
		t.Fatalf("%d lines for a 20-line screen:\n%s", len(lines), view)
	}
	for _, l := range lines {
		if w := lipgloss.Width(l); w > 70 {
			t.Fatalf("line of width %d: %q", w, l)
		}
	}
}

func TestAgentFailureStillCountsAsTracked(t *testing.T) {
	tr := &fakeTracker{
		fail: map[string]error{"acme/app#7": errors.New("tracking acme/app#7 in PRs · w9:p1, but starting claude failed: timeout")},
		results: map[string]tracking.TrackResult{"acme/app#7": {
			Location: tracking.Location{Session: "default", Workspace: "PRs", PaneID: "w9:p1"}, OpenedTab: true,
		}},
	}
	m := loaded(t, tr, suggestion("acme/app", 7, "Fix", nil))
	m, _ = press(m, "space", "enter")
	m, cmd := press(m, "enter")
	m = drain(t, m, cmd)
	view := m.View()
	if !strings.Contains(view, "1 tracked") || strings.Contains(view, "failed,") || strings.Contains(view, "1 failed") ||
		!strings.Contains(view, "starting claude failed") || strings.Contains(view, "started claude") {
		t.Fatalf("view:\n%s", view)
	}
	if m.items[0].Tracked == nil || m.items[0].Tracked.PaneID != "w9:p1" {
		t.Fatalf("item %+v", m.items[0])
	}
}

func TestAlreadyTrackedPRSaysWhere(t *testing.T) {
	tr := &fakeTracker{results: map[string]tracking.TrackResult{"acme/app#7": {
		Location: tracking.Location{Session: "default", Workspace: "reviews", PaneID: "w5:p5"}, AlreadyTracked: true,
	}}}
	m := loaded(t, tr, suggestion("acme/app", 7, "Fix", nil))
	m, _ = press(m, "space", "enter")
	m, cmd := press(m, "enter")
	m = drain(t, m, cmd)
	view := m.View()
	if !strings.Contains(view, "already tracked in reviews · w5:p5") || strings.Contains(view, "opened tab") {
		t.Fatalf("view:\n%s", view)
	}
}

func manySuggestions(n int) []tracking.Suggestion {
	var out []tracking.Suggestion
	for i := range n {
		s := suggestion("acme/app", i+1, "Fix", nil)
		s.Destination.StartPrompt = "Review it"
		out = append(out, s)
	}
	return out
}

func fitsHeight(t *testing.T, view string, h int) {
	t.Helper()
	if n := len(strings.Split(view, "\n")); n > h {
		t.Fatalf("%d lines for a %d-line popup:\n%s", n, h, view)
	}
}

func TestConfirmFitsTheScreen(t *testing.T) {
	m := loaded(t, &fakeTracker{}, manySuggestions(10)...)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 90, Height: 12})
	m, _ = press(next.(model), "a", "enter")
	view := m.View()
	fitsHeight(t, view, 12)
	if !strings.Contains(view, "Track 10 PR(s)?") || !strings.Contains(view, "+5 more") || !strings.Contains(view, "prompt: Review it") {
		t.Fatalf("view:\n%s", view)
	}
}

func TestTrackingKeepsTheCurrentPRVisible(t *testing.T) {
	m := loaded(t, &fakeTracker{}, manySuggestions(12)...)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 90, Height: 10})
	m, _ = press(next.(model), "a", "enter")
	m, cmd := press(m, "enter")
	for range 10 {
		next, c := m.Update(cmd())
		m, cmd = next.(model), c
	}
	view := m.View()
	fitsHeight(t, view, 10)
	if !strings.Contains(view, "acme/app#11") || !strings.Contains(view, "tracking…") {
		t.Fatalf("view:\n%s", view)
	}
	m = drain(t, m, cmd)
	view = m.View()
	fitsHeight(t, view, 10)
	if !strings.Contains(view, "12 tracked") {
		t.Fatalf("view:\n%s", view)
	}
}

func TestCtrlCWhileTrackingWaitsForTheCurrentPR(t *testing.T) {
	tr := &fakeTracker{}
	m := loaded(t, tr, suggestion("acme/app", 7, "Fix", nil), suggestion("other/lib", 3, "Bump", nil))
	m, _ = press(m, "a", "enter")
	m, track := press(m, "enter")
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	m = next.(model)
	if cmd != nil {
		t.Fatalf("ctrl+c quit in the middle of a Track: %T", cmd())
	}
	if !strings.Contains(m.View(), "closing after acme/app#7") {
		t.Fatalf("view:\n%s", m.View())
	}
	next, cmd = m.Update(track())
	if cmd == nil {
		t.Fatal("no quit after the current PR")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatalf("got %T after the current PR", cmd())
	}
	if !slices.Equal(tr.tracked, []string{"acme/app#7"}) {
		t.Fatalf("tracked %v", tr.tracked)
	}
	_ = next
}
