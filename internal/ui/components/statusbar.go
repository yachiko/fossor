package components

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/yachiko/fossor/internal/git"
)

var barStyle = lipgloss.NewStyle().
	Foreground(lipgloss.Color("#626262")).
	Padding(0, 1)

var keyStyle = lipgloss.NewStyle().
	Foreground(lipgloss.Color("#89B4FA"))

var descStyle = lipgloss.NewStyle().
	Foreground(lipgloss.Color("#626262"))

func renderPairs(pairs []string, width int) string {
	var b strings.Builder
	for i := 0; i+1 < len(pairs); i += 2 {
		if b.Len() > 0 {
			b.WriteString("  ")
		}
		b.WriteString(keyStyle.Render(pairs[i]))
		b.WriteString(" ")
		b.WriteString(descStyle.Render(pairs[i+1]))
	}
	return b.String()
}

// StyledPrefix is trusted, already styled text drawn in front of the status
// message. It is not sanitised, so it must never hold repo- or git-supplied text.
type StyledPrefix string

// firstLine returns the first line of s that is not blank, or "".
func firstLine(s string) string {
	for _, line := range strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == '\r' }) {
		if strings.TrimSpace(line) != "" {
			return line
		}
	}
	return ""
}

// StatusBar renders a status bar with help keys and an optional message on a separate line.
// Screen layouts reserve a fixed height for it, so the message and every help
// row take exactly one line each: only the first non-blank line of the message
// is shown, and whatever exceeds width is cut with an ellipsis.
// Each rows entry is a []string of key/description pairs, a string message
// (sanitised before rendering) or a StyledPrefix for that message.
func StatusBar(width int, rows ...interface{}) string {
	var keyLines []string
	var prefix StyledPrefix
	var message string

	for _, row := range rows {
		switch v := row.(type) {
		case []string:
			keyLines = append(keyLines, renderPairs(v, width))
		case string:
			message = firstLine(v)
		case StyledPrefix:
			prefix = v
		}
	}

	msgStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#DBBD70"))
	var lines []string
	if message != "" {
		lines = append(lines, string(prefix)+msgStyle.Render(git.Sanitize(message)))
	} else {
		lines = append(lines, "")
	}
	lines = append(lines, keyLines...)

	// Truncate styled text, after lipgloss has expanded tabs, so that widths are final.
	available := max(0, width-barStyle.GetHorizontalFrameSize())
	for i, line := range lines {
		lines[i] = ansi.Truncate(line, available, "…")
	}

	// MaxWidth only matters when the terminal is narrower than the padding.
	return barStyle.Width(width).MaxWidth(width).Render(strings.Join(lines, "\n"))
}
