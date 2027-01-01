package manageview

import (
	"strings"

	"github.com/yachiko/fossor/internal/git"
)

// viewHistory renders the History tab (scrollable commit log).
func (m *Model) viewHistory() string {
	height := m.contentHeight(2 * sepLines) // top + bottom separators
	result := m.tabResult(2 * sepLines)
	height -= strings.Count(result, "\n")

	m.commitsView.Width = m.width - 4
	m.commitsView.Height = height

	var content string
	if m.commitsErr != nil {
		content = errorStyle.Render("  " + git.Sanitize(m.commitsErr.Error()) + " (ctrl+r to retry)\n")
	} else if !m.commitsLoaded {
		content = "  Loading commits...\n"
	} else {
		content = m.commitsView.View() + "\n"
	}

	return m.renderWithChrome(content, result, []string{
		"↑↓", "scroll", "tab", "switch", "esc", "back", "q", "quit",
	})
}
