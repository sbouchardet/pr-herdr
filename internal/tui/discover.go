// Package tui draws pr-herdr's terminal screens. It holds no rule: it shows what
// the tracking core returns and passes the user's choices back to it.
package tui

import (
	"context"
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/sbouchardet/pr-herdr/internal/tracking"
)

// RunDiscover runs the discover screen, in the alternate screen, until the user quits.
func RunDiscover(ctx context.Context, d tracking.Discoverer, t tracking.Tracker) error {
	_, err := tea.NewProgram(newModel(ctx, d, t), tea.WithAltScreen(), tea.WithContext(ctx)).Run()
	return err
}

type phase int

const (
	phaseLoading phase = iota
	phaseList
	phaseConfirm
	phaseTracking
	phaseDone
)

type job struct {
	s    tracking.Suggestion
	done bool
	res  tracking.TrackResult
	err  error
}

type model struct {
	ctx      context.Context
	discover tracking.Discoverer
	tracker  tracking.Tracker

	phase phase
	spin  spinner.Model

	items     []tracking.Suggestion
	searchErr error // some searches failed; items holds the others' PRs
	marked    map[string]bool
	cursor    int
	filter    string
	filtering bool
	flash     string

	jobs     []job
	jobIdx   int
	quitting bool

	width, height int
}

type loadedMsg struct {
	items []tracking.Suggestion
	err   error
}

type trackedMsg struct {
	res tracking.TrackResult
	err error
}

func newModel(ctx context.Context, d tracking.Discoverer, t tracking.Tracker) model {
	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = styleAccent
	return model{ctx: ctx, discover: d, tracker: t, spin: sp, marked: map[string]bool{}, width: 100, height: 30}
}

func (m model) Init() tea.Cmd {
	return tea.Batch(m.spin.Tick, func() tea.Msg {
		items, err := m.discover.Suggest(m.ctx)
		return loadedMsg{items, err}
	})
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd
	case loadedMsg:
		m.items, m.searchErr, m.phase = msg.items, msg.err, phaseList
	case trackedMsg:
		return m.tracked(msg)
	case tea.KeyMsg:
		return m.key(msg)
	}
	return m, nil
}

func (m model) key(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	if k.String() == "ctrl+c" {
		if m.phase == phaseTracking {
			m.quitting = true
			return m, nil
		}
		return m, tea.Quit
	}
	m.flash = ""
	switch m.phase {
	case phaseLoading:
		if k.Type == tea.KeyEsc || k.String() == "q" {
			return m, tea.Quit
		}
	case phaseList:
		if m.filtering {
			return m.filterKey(k), nil
		}
		return m.listKey(k)
	case phaseConfirm:
		switch k.String() {
		case "enter", "y":
			return m.startTracking()
		case "esc", "n", "backspace":
			m.phase = phaseList
		}
	case phaseDone:
		return m, tea.Quit
	}
	return m, nil
}

func (m model) filterKey(k tea.KeyMsg) model {
	switch k.Type {
	case tea.KeyEsc:
		m.filtering, m.filter = false, ""
	case tea.KeyEnter:
		m.filtering = false
	case tea.KeyBackspace:
		if r := []rune(m.filter); len(r) > 0 {
			m.filter = string(r[:len(r)-1])
		}
	case tea.KeyRunes, tea.KeySpace:
		m.filter += string(k.Runes)
	}
	m.cursor = 0
	return m
}

func (m model) listKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	visible := m.visible()
	switch k.String() {
	case "esc", "q":
		if m.filter != "" {
			m.filter, m.cursor = "", 0
			return m, nil
		}
		return m, tea.Quit
	case "up", "k":
		m.cursor = max(m.cursor-1, 0)
	case "down", "j":
		m.cursor = min(m.cursor+1, max(len(visible)-1, 0))
	case "/":
		m.filtering = true
	case " ", "x":
		if len(visible) == 0 {
			return m, nil
		}
		s := visible[m.cursor]
		if s.Tracked != nil {
			m.flash = fmt.Sprintf("%s is already tracked in %s. Untrack it from its pane.", s.Key, s.Tracked)
			return m, nil
		}
		m.toggle(s.Key)
		m.cursor = min(m.cursor+1, len(visible)-1)
	case "a":
		m.toggleAll(visible)
	case "enter":
		if len(m.marked) == 0 {
			m.flash = "Check at least one PR with space."
			return m, nil
		}
		m.phase = phaseConfirm
	}
	return m, nil
}

func (m *model) toggle(key string) {
	if m.marked[key] {
		delete(m.marked, key)
		return
	}
	m.marked[key] = true
}

func (m *model) toggleAll(visible []tracking.Suggestion) {
	all := true
	for _, s := range visible {
		if s.Tracked == nil && !m.marked[s.Key] {
			all = false
		}
	}
	for _, s := range visible {
		switch {
		case s.Tracked != nil:
		case all:
			delete(m.marked, s.Key)
		default:
			m.marked[s.Key] = true
		}
	}
}

func (m model) visible() []tracking.Suggestion {
	f := strings.ToLower(m.filter)
	var out []tracking.Suggestion
	for _, s := range m.items {
		if f == "" || strings.Contains(strings.ToLower(s.Key+" "+s.Snapshot.Title+" "+s.Snapshot.Author), f) {
			out = append(out, s)
		}
	}
	return out
}

func (m model) startTracking() (tea.Model, tea.Cmd) {
	m.jobs = nil
	for _, s := range m.items {
		if m.marked[s.Key] {
			m.jobs = append(m.jobs, job{s: s})
		}
	}
	m.phase, m.jobIdx = phaseTracking, 0
	return m, m.trackNext()
}

func (m model) trackNext() tea.Cmd {
	key := m.jobs[m.jobIdx].s.Key
	return func() tea.Msg {
		res, err := m.tracker.Track(m.ctx, key, tracking.Target{})
		return trackedMsg{res, err}
	}
}

func (m model) tracked(msg trackedMsg) (tea.Model, tea.Cmd) {
	m.jobs = append([]job(nil), m.jobs...)
	j := &m.jobs[m.jobIdx]
	j.done, j.res, j.err = true, msg.res, msg.err
	if msg.res.Location.PaneID != "" {
		m.markTracked(j.s.Key, msg.res.Location)
	}
	m.jobIdx++
	if m.quitting {
		return m, tea.Quit
	}
	if m.jobIdx < len(m.jobs) {
		return m, m.trackNext()
	}
	m.phase, m.marked = phaseDone, map[string]bool{}
	return m, nil
}

func (m *model) markTracked(key string, loc tracking.Location) {
	m.items = append([]tracking.Suggestion(nil), m.items...)
	for i := range m.items {
		if m.items[i].Key == key {
			m.items[i].Tracked = &loc
		}
	}
}
