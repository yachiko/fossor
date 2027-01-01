package manageview

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/yachiko/fossor/internal/git"
	"github.com/yachiko/fossor/internal/ui/common"
)

const (
	// maxErrorLines is how much of an error is shown: enough for the cause and a
	// few of the files or hints Git lists with it, without displacing the lists.
	maxErrorLines = 4
	// minPanelLines is what an error leaves to the lists on short terminals.
	minPanelLines = 3
)

// showResult makes the outcome of an action the one on display. It stays on the
// Status tab, and on the current tab until the user leaves it.
func (m *Model) showResult(action, output string, err error) {
	m.lastAction, m.lastOutput, m.lastErr = action, output, err
	m.resultTab = m.activeTab
	m.failedLoad = ""
}

// resultBlock renders the outcome of the last action on at most room lines, but
// at least one. Each line fits the width and ends with a newline.
func (m *Model) resultBlock(room int) string {
	if m.lastAction == "" {
		return ""
	}
	label := truncateMiddle(plainLine(m.lastAction), max(m.width/2, 3))
	firstWidth := m.width - lipgloss.Width("  "+label+": ")
	head := "  " + lipgloss.NewStyle().Foreground(common.ColorAccent).Render(label) + ": "
	fit := lipgloss.NewStyle().MaxWidth(max(m.width, 1))

	if m.lastErr == nil {
		result := "done"
		if m.lastOutput != "" {
			result = plainLine(m.lastOutput)
		}
		done := lipgloss.NewStyle().Foreground(common.ColorGreen)
		return fit.Render(head+done.Render(truncateEnd(result, firstWidth))) + "\n"
	}

	hint := lockHint(m.lastErr)
	if hint != "" {
		if m.activeTab != TabStatus {
			hint = disabledStyle.Render("  "+lockKey+" on the Status tab checks lock files") + "\n"
		}
		room--
	}
	var b strings.Builder
	for i, line := range errorLines(m.lastErr, room, firstWidth, m.width-4) {
		prefix := head
		if i > 0 {
			prefix = "    "
		}
		b.WriteString(fit.Render(prefix+errorStyle.Render(line)) + "\n")
	}
	if hint != "" {
		b.WriteString(fit.Render(strings.TrimSuffix(hint, "\n")) + "\n")
	}
	return b.String()
}

// errorLines returns what is shown of an error: at most room lines, but at least
// one, safe to display and cut to the width of the first and of the other lines.
func errorLines(err error, room, firstWidth, width int) []string {
	lines, omitted := git.ErrorLines(err, max(1, min(room, maxErrorLines)))
	if len(lines) == 0 {
		lines = []string{"failed"}
	}
	for i, line := range lines {
		if i > 0 {
			firstWidth = width
		}
		more := ""
		if i == len(lines)-1 && omitted > 0 {
			more = fmt.Sprintf(" (+%d lines)", omitted)
		}
		lines[i] = truncateEnd(plainLine(line), firstWidth-len(more)) + more
	}
	return lines
}

// listError renders the error of a tab that is one wide list, on at most room
// lines.
func (m *Model) listError(err error, room int) string {
	const retry = " (ctrl+r to retry)"
	lines := errorLines(err, room, m.width-2-len(retry), m.width-4)
	lines[0] += retry
	return errorStyle.Render("  "+strings.Join(lines, "\n    ")) + "\n"
}

// columnError renders the error of a list or diff in a column, which wraps it.
func columnError(err error) string {
	const uncut = 1 << 20
	return errorStyle.Render("  "+strings.Join(errorLines(err, maxErrorLines, uncut, uncut), "\n  ")) + "\n"
}

// tabResult is resultBlock for the tabs other than Status, where chrome lines
// besides the header and status bar are taken. It is "" when there is no room.
func (m *Model) tabResult(chrome int) string {
	room := m.height - headerLines - m.statusBarLines() - chrome - minPanelLines
	if m.resultTab != m.activeTab || room < 1 {
		return ""
	}
	result := m.resultBlock(room)
	if strings.Count(result, "\n") > room {
		return "" // one line of room, but the lock hint needs a second
	}
	return result
}

// statusText is the message of the status bar. That line is always there, so
// announcing a short action does not make the layout jump.
func (m *Model) statusText() string {
	if m.branchInputMode && m.branchInputNote != "" {
		return m.branchInputNote
	}
	room := m.width - 2 // the bar has padding
	if m.running == "" {
		text := m.statusMsg
		if text == "" {
			text = m.notice
		}
		// The application may pass an error of several lines on.
		return truncateEnd(plainLine(firstLine(text)), room)
	}
	const before, after = "running ", "…"
	room -= lipgloss.Width(before + after)
	return before + truncateMiddle(plainLine(m.running), max(room, 3)) + after
}

// plainLine makes one line of untrusted text safe to measure and display.
func plainLine(s string) string {
	return strings.ReplaceAll(git.Sanitize(s), "\t", "  ")
}

// truncateEnd shortens s to at most width terminal cells.
func truncateEnd(s string, width int) string {
	switch {
	case width < 1:
		return ""
	case lipgloss.Width(s) <= width:
		return s
	case width == 1:
		return "…"
	}
	return lipgloss.NewStyle().MaxWidth(width-1).Render(s) + "…"
}
