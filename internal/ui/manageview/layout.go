package manageview

import (
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/yachiko/fossor/internal/ui/components"
)

// Layout constants — shared header and chrome line counts.
const (
	headerLines = 3 // repo name + info + tabs
	sepLines    = 1 // one "───" line
)

// Every tab fits a terminal of at least this size, in every state. A smaller one
// only has to work: the frame may then be taller than the terminal, of which
// Bubble Tea shows the end, and lines are cut on the right.
const (
	minWidth  = 80
	minHeight = 24
)

// separator returns a full-width horizontal rule with indent.
func separator(width int) string {
	return "  " + strings.Repeat("─", max(width-4, 0))
}

// contentHeight returns available lines for tab content, given extra chrome lines
// (separators, table headers, etc.) consumed by the specific tab.
func (m *Model) contentHeight(extraChrome int) int {
	h := m.height - headerLines - m.statusBarLines() - extraChrome
	if h < 3 {
		h = 3
	}
	return h
}

// renderWithChrome wraps tab content with top/bottom separators, padding, the
// given result of the last action, and status bar.
func (m *Model) renderWithChrome(content, result string) string {
	var b strings.Builder
	sep := separator(m.width)

	b.WriteString(sep + "\n")
	b.WriteString(content)

	// Pad to push bottom separator + status bar to the bottom
	lines := strings.Count(b.String(), "\n")
	below := result + m.confirmLine()
	target := m.height - headerLines - m.statusBarLines() - sepLines - strings.Count(below, "\n")
	for i := lines; i < target; i++ {
		b.WriteString("\n")
	}

	b.WriteString(sep + "\n")
	b.WriteString(below)
	b.WriteString(m.statusBar())

	return b.String()
}

// helpPairs lists what the keys do now, as key and description in turn.
func (m *Model) helpPairs() []string {
	switch {
	case m.branchInputMode:
		return []string{"enter", m.branchInputAction, "esc", "cancel"}
	case m.mode == modeInput:
		return []string{"enter", m.actions[m.pendingIdx].Name, "esc", "cancel"}
	case m.mode == modeCommit:
		return []string{"ctrl+d", "commit", "pgup/dn", "scroll diff", "esc", "cancel"}
	}
	switch m.activeTab {
	case TabHistory:
		return []string{"↑↓", "scroll", "tab", "switch", "esc", "back", "q", "quit"}
	case TabStash:
		return []string{"↑↓", "entries", "pgup/dn", "diff", "p", "pop", "d", "drop", "tab", "switch", "esc", "back", "q", "quit"}
	case TabBranches:
		return []string{"↑↓", "select", "↵/s", "switch", "n", "new", "r", "rename", "d", "delete", "D", "force del", "tab", "switch tab", "esc", "back", "q", "quit"}
	default:
		return []string{"↑↓", "files", "pgup/dn", "diff", "x", "discard", "X", "delete", "tab", "switch", "esc", "back", "q", "quit"}
	}
}

// statusBar renders the message and the help keys. The help wraps when it is wider
// than the terminal, and so does the note of the branch-name input.
func (m *Model) statusBar() string {
	return components.StatusBar(m.width, m.helpPairs(), m.statusText())
}

func (m *Model) statusBarLines() int { return lipgloss.Height(m.statusBar()) }

// renderTwoColumns joins two content strings side by side at a fixed height.
func renderTwoColumns(left, right string, leftWidth, rightWidth, height int) string {
	leftCol := lipgloss.NewStyle().Width(leftWidth).Height(height).MaxHeight(height).Render(strings.TrimRight(left, "\n"))
	rightCol := lipgloss.NewStyle().Width(rightWidth).Height(height).MaxHeight(height).Render(strings.TrimRight(right, "\n"))
	return "  " + lipgloss.JoinHorizontal(lipgloss.Top, leftCol, " ", rightCol)
}
