package manageview

import (
	"strings"
)

// viewHistory renders the History tab (scrollable commit log).
func (m *Model) viewHistory() string {
	height := m.contentHeight(2 * sepLines) // top + bottom separators
	result := m.tabResult(2 * sepLines)
	height -= strings.Count(result, "\n")

	m.commitsView.Width = max(m.width-4, 1)
	m.commitsView.Height = height

	var content string
	if m.commitsErr != nil {
		content = m.listError(m.commitsErr, height)
	} else if !m.commitsLoaded {
		content = "  Loading commits...\n"
	} else {
		content = m.commitsView.View() + "\n"
	}

	return m.renderWithChrome(content, result)
}
