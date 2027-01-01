package manageview

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
)

func TestErrorFitsTheFrame(t *testing.T) {
	var text strings.Builder
	text.WriteString("noise \x1b[2J\nerror: " + strings.Repeat("目录 long ", 60) + "\n")
	for i := range 50 {
		fmt.Fprintf(&text, "\tfile%d\u009b2J\x07\n", i)
	}
	text.WriteString("hint: try again\n")
	lock := errors.New("fatal: Unable to create '/r/.git/index.lock': File exists.\n\nAnother git process seems to be running\nc\nd\ne")

	for _, err := range []error{errors.New(text.String()), lock} {
		for _, tab := range []int{TabStatus, TabHistory, TabStash, TabBranches} {
			for _, width := range []int{20, 40, 80, 120, 160} {
				for _, height := range []int{10, 16, 24, 30, 40} {
					m := newConfirmModel(tab)
					m.SetSize(width, height)
					before := lipgloss.Height(m.View())
					m.showResult("delete "+strings.Repeat("x/", 100), "", err)
					view := m.View()
					after := lipgloss.Height(view)
					// At least one line is always shown on the Status tab, as before.
					if after > max(before, height) && (tab != TabStatus || after > before+2) {
						t.Errorf("tab %d, %dx%d: frame grew from %d to %d lines", tab, width, height, before, after)
					}
					if !strings.Contains(view, "esc") {
						t.Errorf("tab %d, %dx%d: key help is gone", tab, width, height)
					}
					block := strings.TrimSuffix(m.resultBlock(100), "\n")
					lines := strings.Split(block, "\n")
					if len(lines) > maxErrorLines+1 {
						t.Errorf("error takes %d lines", len(lines))
					}
					for _, line := range lines {
						if lipgloss.Width(line) > width || strings.ContainsAny(line, "\t\x07\u009b") || strings.Contains(line, "\x1b[2J") {
							t.Errorf("width %d: bad line %q", width, line)
						}
					}
				}
			}
		}
	}
}

func TestErrorLinesAreShownSeparately(t *testing.T) {
	m := newConfirmModel(TabStatus)
	m.showResult("switch x", "", errors.New("error: these files would be overwritten:\n\ta\n\tb\n\tc\n\td\nAborting"))
	want := "  switch x: error: these files would be overwritten:\n      a\n      b\n      c (+2 lines)\n"
	if got := m.resultBlock(10); got != want {
		t.Errorf("block =\n%q, want\n%q", got, want)
	}
}
