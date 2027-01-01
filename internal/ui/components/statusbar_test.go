package components

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

var testHelp = []string{"↵", "manage", "space", "toggle group", "s", "search", "q", "quit"}

func forceColor(t *testing.T) {
	t.Helper()
	profile := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(profile) })
}

// barLines renders a status bar and checks that it is two lines tall and, for
// real terminal widths, no wider than the terminal.
func barLines(t *testing.T, width int, rows ...interface{}) []string {
	t.Helper()
	bar := StatusBar(width, rows...)
	lines := strings.Split(bar, "\n")
	if len(lines) != 2 {
		t.Fatalf("width %d: got %d lines, want 2:\n%s", width, len(lines), bar)
	}
	for _, line := range lines {
		if got := lipgloss.Width(line); width > 0 && got > width {
			t.Errorf("width %d: line is %d cells wide: %q", width, got, line)
		}
	}
	return lines
}

func plain(line string) string {
	return strings.TrimSpace(ansi.Strip(line))
}

func TestStatusBarShortMessage(t *testing.T) {
	lines := barLines(t, 80, testHelp, "pull alpha: done")
	if got := plain(lines[0]); got != "pull alpha: done" {
		t.Errorf("message = %q", got)
	}
	if got := plain(lines[1]); got != "↵ manage  space toggle group  s search  q quit" {
		t.Errorf("help = %q", got)
	}
}

func TestStatusBarShowsFirstNonEmptyLine(t *testing.T) {
	for _, message := range []string{
		"pull alpha: error: no\nhint: try again\n: exit status 1",
		"pull alpha: error: no\r\nhint: try again",
		"pull alpha: error: no\rhint: try again",
		"\n  \r\npull alpha: error: no\nhint: try again",
	} {
		if got := plain(barLines(t, 80, testHelp, message)[0]); got != "pull alpha: error: no" {
			t.Errorf("message %q rendered as %q", message, got)
		}
	}
	if got := plain(barLines(t, 80, testHelp, "\n \n")[0]); got != "" {
		t.Errorf("blank message rendered as %q", got)
	}
}

func TestStatusBarFitsAnyWidth(t *testing.T) {
	forceColor(t)
	prefix := StyledPrefix("\x1b[38;2;137;179;250m⣾ \x1b[0m ")
	messages := map[string]string{
		"empty":     "",
		"words":     strings.Repeat("error: cannot pull ", 30),
		"one word":  strings.Repeat("x", 500),
		"multiline": strings.Repeat("error: cannot pull\n", 30),
		"cjk":       strings.Repeat("日本語", 100),
		"emoji":     strings.Repeat("a👩‍💻🇵🇱❤️ ", 60),
		"tabs":      strings.Repeat("a\tb", 60),
	}
	for name, message := range messages {
		t.Run(name, func(t *testing.T) {
			for width := -3; width <= 82; width++ {
				barLines(t, width, testHelp, message)
				barLines(t, width, testHelp, prefix, message)
			}
		})
	}
}

func TestStatusBarTruncatesWithEllipsis(t *testing.T) {
	forceColor(t)
	prefix := StyledPrefix("\x1b[38;2;137;179;250m⣾ \x1b[0m ")
	for _, tc := range []struct {
		prefix        StyledPrefix
		message, want string
	}{
		{"", "0123456789", "0123456789"}, // exact fit
		{"", "0123456789a", "012345678…"},
		{prefix, "0123456", "⣾  0123456"}, // exact fit next to the prefix
		{prefix, "01234567", "⣾  012345…"},
		{"", "日本語日本語", "日本語日…"},
	} {
		t.Run(fmt.Sprintf("%q", tc.message), func(t *testing.T) {
			line := barLines(t, 12, testHelp, tc.prefix, tc.message)[0]
			if got := plain(line); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
			if !strings.Contains(line, string(tc.prefix)) {
				t.Errorf("line %q lost the styled prefix", line)
			}
		})
	}
	if got := plain(barLines(t, 20, testHelp, "")[1]); got != "↵ manage  space t…" {
		t.Errorf("narrow help = %q", got)
	}
}

func TestStatusBarSanitisesMessage(t *testing.T) {
	line := barLines(t, 80, testHelp, "evil\x1b[2Jrepo\nmore")[0]
	if got := strings.TrimSpace(line); got != "evil?[2Jrepo" {
		t.Errorf("message = %q, want ESC neutralised", got)
	}
}
