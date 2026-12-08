package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/sbouchardet/pr-herdr/internal/config"
	"github.com/sbouchardet/pr-herdr/internal/tracking"
)

var (
	styleAccent  = lipgloss.NewStyle().Foreground(lipgloss.Color("6"))
	styleDim     = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	styleBold    = lipgloss.NewStyle().Bold(true)
	styleOK      = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	styleBad     = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	styleWarn    = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	styleHeader  = lipgloss.NewStyle().Foreground(lipgloss.Color("5")).Bold(true)
	styleCursor  = lipgloss.NewStyle().Background(lipgloss.Color("236"))
	styleTitle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("0")).Background(lipgloss.Color("6")).Padding(0, 1)
	styleDetail  = lipgloss.NewStyle().Border(lipgloss.NormalBorder(), true, false, false, false).BorderForeground(lipgloss.Color("8"))
	styleKeyHint = lipgloss.NewStyle().Foreground(lipgloss.Color("7"))
)

const (
	detailLines   = 4
	minKeyWidth   = 16
	maxKeyWidth   = 36
	statusWidth   = 16
	rightWidth    = 30
	minTitleWidth = 20
)

func (m model) View() string {
	w := max(m.width, 40)
	head := styleTitle.Render("PR Herdr · discover")
	var view string
	switch m.phase {
	case phaseLoading:
		view = head + "\n\n " + m.spin.View() + " running the [discover] searches…"
	case phaseList:
		view = m.viewList(head, w)
	case phaseConfirm:
		view = m.viewConfirm(head, w)
	default:
		view = m.viewTracking(head, w)
	}
	return fitWidth(view, w)
}

func fitWidth(view string, w int) string {
	lines := strings.Split(view, "\n")
	for i, l := range lines {
		lines[i] = ansi.Truncate(l, w, "")
	}
	return strings.Join(lines, "\n")
}

func (m model) viewList(head string, w int) string {
	if len(m.items) == 0 && m.searchErr != nil {
		return head + "\n\n" + styleBad.Render(" "+m.searchErr.Error()) + "\n\n" + styleKeyHint.Render(" esc quit")
	}
	tracked := 0
	for _, s := range m.items {
		if s.Tracked != nil {
			tracked++
		}
	}
	head += styleDim.Render(fmt.Sprintf("   %d PRs · %d tracked · %d checked", len(m.items), tracked, len(m.marked)))
	out := []string{head}
	if m.searchErr != nil {
		out = append(out, styleWarn.Render(" "+ansi.Truncate(oneLine(m.searchErr.Error()), w-2, "…")))
	}
	if m.filtering || m.filter != "" {
		cur := ""
		if m.filtering {
			cur = "▏"
		}
		out = append(out, styleAccent.Render(" / ")+m.filter+cur)
	}
	out = append(out, "")

	visible := m.visible()
	rows, cursorRow := m.rows(visible, w)
	listH := max(m.height-len(out)-detailLines-2, 3)
	off := 0
	if cursorRow >= listH {
		off = cursorRow - listH + 1
	}
	body := rows[min(off, len(rows)):min(off+listH, len(rows))]
	for len(body) < listH {
		body = append(body, "")
	}
	out = append(out, body...)
	detail := strings.Repeat("\n", detailLines-1)
	if len(visible) > 0 {
		detail = m.detail(visible[m.cursor], w)
	}
	out = append(out, styleDetail.Width(w).Render(detail), m.footer())
	return strings.Join(out, "\n")
}

func (m model) rows(visible []tracking.Suggestion, w int) ([]string, int) {
	if len(m.items) == 0 {
		return []string{styleDim.Render(" the [discover] searches found no PR")}, 0
	}
	if len(visible) == 0 {
		return []string{styleDim.Render(" no PR matches the filter")}, 0
	}
	var rows []string
	cursorRow, lastQuery := 0, ""
	for i, s := range visible {
		if s.Query != lastQuery {
			if lastQuery != "" {
				rows = append(rows, "")
			}
			rows = append(rows, styleHeader.Render(" "+s.Query))
			lastQuery = s.Query
		}
		if i == m.cursor {
			cursorRow = len(rows)
		}
		rows = append(rows, m.row(s, i == m.cursor, w))
	}
	return rows, cursorRow
}

func (m model) row(s tracking.Suggestion, cursor bool, w int) string {
	pointer := "  "
	if cursor {
		pointer = styleAccent.Render("▸ ")
	}
	box := "[ ]"
	switch {
	case s.Tracked != nil:
		box = styleOK.Render("[✓]")
	case m.marked[s.Key]:
		box = styleAccent.Render("[x]")
	}
	keyW := m.keyWidth()
	rightW := rightWidth
	if w-(2+4+keyW+1+statusWidth+2+rightW)-1 < minTitleWidth {
		rightW = 0
	}
	titleW := max(w-(2+4+keyW+1+statusWidth+2+rightW)-1, 10)
	title := ansi.Truncate(s.Snapshot.Title, titleW, "…")
	if s.Snapshot.Draft {
		title = styleDim.Render(ansi.Truncate("draft · "+s.Snapshot.Title, titleW, "…"))
	}
	line := pointer + box + " " +
		pad(ansi.Truncate(s.Key, keyW, "…"), keyW) + " " +
		pad(title, titleW) + " " +
		pad(statusBadge(s), statusWidth)
	if rightW > 0 {
		line += "  " + ansi.Truncate(m.rightInfo(s), rightW, "…")
	}
	if cursor {
		return styleCursor.Width(w).Render(line)
	}
	return line
}

func (m model) keyWidth() int {
	w := minKeyWidth
	for _, s := range m.items {
		w = max(w, len(s.Key))
	}
	return min(w, maxKeyWidth)
}

func (m model) rightInfo(s tracking.Suggestion) string {
	if s.Tracked != nil {
		return styleOK.Render("tracked · " + s.Tracked.String())
	}
	d := s.Destination
	if d.Workspace == "" {
		return styleWarn.Render("no workspace configured")
	}
	txt := "→ " + d.Workspace
	if d.Agent != "" {
		txt += " · " + d.Agent
	}
	if d.StartPrompt != "" {
		txt += " · prompt"
	}
	if m.marked[s.Key] {
		return styleAccent.Render(txt)
	}
	return styleDim.Render(txt)
}

func statusBadge(s tracking.Suggestion) string {
	var parts []string
	switch s.Snapshot.CI {
	case "SUCCESS":
		parts = append(parts, styleOK.Render("● CI"))
	case "FAILURE", "ERROR":
		parts = append(parts, styleBad.Render("● CI"))
	case "":
		parts = append(parts, styleDim.Render("○ CI"))
	default:
		parts = append(parts, styleWarn.Render("● CI"))
	}
	switch s.Snapshot.ReviewDecision {
	case "APPROVED":
		parts = append(parts, styleOK.Render("approved"))
	case "CHANGES_REQUESTED":
		parts = append(parts, styleBad.Render("changes"))
	case "REVIEW_REQUIRED":
		parts = append(parts, styleWarn.Render("review"))
	}
	return strings.Join(parts, " ")
}

func (m model) detail(s tracking.Suggestion, w int) string {
	l1 := styleBold.Render(s.Key) + "  " + s.Snapshot.Title
	l2 := styleDim.Render(fmt.Sprintf("by %s · found by %q", s.Snapshot.Author, s.Query))
	var l3, l4 string
	switch d := s.Destination; {
	case s.Tracked != nil:
		l3 = styleOK.Render("Tracked in " + s.Tracked.String() + ".")
		l4 = styleDim.Render("To stop tracking it, run `pr-herdr untrack` in its pane: the pane stays open.")
	case d.Workspace == "":
		l3 = styleWarn.Render("No workspace for its tab: set workspace in [defaults] or in a [[repos]] entry.")
	default:
		from := "[defaults]"
		if d.Source != config.SourceDefaults {
			from = "[[repos]] " + d.Source
		}
		l3 = fmt.Sprintf("Tracking opens a tab in %s › %s", d.Session, d.Workspace)
		if d.Cwd != "" {
			l3 += " (" + d.Cwd + ")"
		}
		l3 += styleDim.Render("  from " + from)
		switch {
		case d.Agent == "":
			l4 = styleDim.Render("No agent is started.")
		case d.StartPrompt == "":
			l4 = "Starts " + d.Agent + styleDim.Render(", idle: no start_prompt.")
		default:
			l4 = "Starts " + d.Agent + " and sends: " + styleAccent.Render("“"+oneLine(d.StartPrompt)+"”")
		}
	}
	lines := []string{l1, l2, l3, l4}
	for i, l := range lines {
		lines[i] = " " + ansi.Truncate(l, w-2, "…")
	}
	return strings.Join(lines, "\n")
}

func (m model) footer() string {
	if m.flash != "" {
		return styleWarn.Render(" " + m.flash)
	}
	if m.filtering {
		return styleKeyHint.Render(" type to filter · enter keep · esc clear")
	}
	enter := "enter track"
	if n := len(m.marked); n > 0 {
		enter = styleAccent.Render(fmt.Sprintf("enter track %d", n))
	}
	return styleKeyHint.Render(" ↑↓ move · space check · a check all · / filter · ") + enter + styleKeyHint.Render(" · esc quit")
}

func (m model) viewConfirm(head string, w int) string {
	out := []string{head, "", styleBold.Render(fmt.Sprintf(" Track %d PR(s)?", len(m.marked))), ""}
	var lines []string
	for _, s := range m.items {
		if m.marked[s.Key] {
			lines = append(lines, confirmLine(s, m.keyWidth(), w))
		}
	}
	room := max(m.height-len(out)-2, 1)
	if len(lines) > room {
		lines = append(lines[:room-1], styleDim.Render(fmt.Sprintf(" +%d more", len(lines)-room+1)))
	}
	out = append(out, lines...)
	out = append(out, "", styleKeyHint.Render(" enter confirm · esc back"))
	return strings.Join(out, "\n")
}

func confirmLine(s tracking.Suggestion, keyW, w int) string {
	d := s.Destination
	what := fmt.Sprintf("→ %s › %s", d.Session, d.Workspace)
	switch {
	case d.Agent != "" && d.StartPrompt != "":
		what += " · start " + d.Agent + " · " + styleAccent.Render("prompt: "+oneLine(d.StartPrompt))
	case d.Agent != "":
		what += " · start " + d.Agent + " idle"
	}
	return ansi.Truncate(" "+pad(styleBold.Render(s.Key), keyW)+" "+styleDim.Render(what), w, "…")
}

func (m model) viewTracking(head string, w int) string {
	out := []string{head, ""}
	ok, failed := 0, 0
	var lines []string
	for i, j := range m.jobs {
		var mark, msg string
		switch {
		case j.done && j.res.Location.PaneID == "" && j.err != nil:
			failed++
			mark, msg = styleBad.Render("✗"), styleBad.Render(oneLine(j.err.Error()))
		case j.done && j.err != nil:
			ok++
			mark, msg = styleWarn.Render("!"), styleWarn.Render(oneLine(j.err.Error()))
		case j.done:
			ok++
			mark, msg = styleOK.Render("✓"), trackedLine(j)
		case i == m.jobIdx:
			mark, msg = m.spin.View(), "tracking…"
		default:
			mark, msg = styleDim.Render("·"), styleDim.Render("waiting")
		}
		lines = append(lines, " "+mark+" "+pad(styleBold.Render(j.s.Key), m.keyWidth())+" "+ansi.Truncate(msg, w-m.keyWidth()-6, "…"))
	}
	room := m.height - len(out)
	switch {
	case m.phase == phaseDone:
		room -= 4
	case m.quitting:
		room -= 2
	}
	room = max(room, 1)
	end := min(max(m.jobIdx+1, room), len(lines))
	out = append(out, lines[max(end-room, 0):end]...)
	if m.quitting && m.jobIdx < len(m.jobs) {
		out = append(out, "", styleWarn.Render(" closing after "+m.jobs[m.jobIdx].s.Key+" finishes"))
	}
	if m.phase == phaseDone {
		sum := styleOK.Render(fmt.Sprintf("%d tracked", ok))
		if failed > 0 {
			sum += ", " + styleBad.Render(fmt.Sprintf("%d failed", failed))
		}
		out = append(out, "", " "+sum+styleDim.Render(". The daemon follows them from its next cycle."), "", styleKeyHint.Render(" any key closes"))
	}
	return strings.Join(out, "\n")
}

func trackedLine(j job) string {
	r := j.res
	if r.AlreadyTracked {
		return "already tracked in " + r.Location.String()
	}
	parts := []string{"opened tab " + r.Location.String()}
	if r.AgentStarted {
		parts = append(parts, "started "+j.s.Destination.Agent)
	}
	if r.PromptSent {
		parts = append(parts, "sent the start prompt")
	}
	return strings.Join(parts, " · ")
}

func pad(s string, w int) string {
	if gap := w - lipgloss.Width(s); gap > 0 {
		return s + strings.Repeat(" ", gap)
	}
	return s
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
