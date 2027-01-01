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
	lines, omitted := git.ErrorLines(m.lastErr, max(1, min(room, maxErrorLines)))
	if len(lines) == 0 {
		lines = []string{"failed"}
	}
	var b strings.Builder
	for i, line := range lines {
		prefix, width := head, firstWidth
		if i > 0 {
			prefix, width = "    ", m.width-4
		}
		more := ""
		if i == len(lines)-1 && omitted > 0 {
			more = fmt.Sprintf(" (+%d lines)", omitted)
		}
		text := truncateEnd(plainLine(line), width-len(more)) + more
		b.WriteString(fit.Render(prefix+errorStyle.Render(text)) + "\n")
	}
	if hint != "" {
		b.WriteString(fit.Render(strings.TrimSuffix(hint, "\n")) + "\n")
	}
	return b.String()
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
	if m.running == "" {
		if m.statusMsg == "" {
			return m.notice
		}
		return m.statusMsg
	}
	const before, after = "running ", "…"
	room := m.width - 2 - lipgloss.Width(before+after) // the bar has padding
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
