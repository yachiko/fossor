package manageview

import (
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/cursor"
	tea "github.com/charmbracelet/bubbletea"
)

// clipboardMsg has the shape of the private message textinput answers ctrl+v
// with: a string.
type clipboardMsg string

func bracketedPaste(text string) tea.Msg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text), Paste: true}
}

func TestBranchInputBlinks(t *testing.T) {
	for _, flow := range branchInputFlows {
		t.Run(flow.name, func(t *testing.T) {
			m := newBranchesModel()
			m.branchInput.Cursor.BlinkSpeed = 1 // nanosecond
			cmd := m.Update(runeKey(flow.open))
			for i := range 3 {
				if cmd == nil {
					t.Fatalf("no blink command after %d ticks", i)
				}
				tick, ok := cmd().(cursor.BlinkMsg)
				if !ok {
					t.Fatalf("command produced %T, want a blink tick", tick)
				}
				before := m.branchInput.Cursor.Blink
				if handled, _ := m.HandleInternalMsg(tick); handled {
					t.Fatal("the tick did not reach Update")
				}
				cmd = m.Update(tick)
				if m.branchInput.Cursor.Blink == before {
					t.Fatalf("tick %d did not toggle the cursor", i)
				}
			}

			tick := cmd()
			m.Update(tea.KeyMsg{Type: tea.KeyEsc})
			before := m.branchInput.Cursor.Blink
			if next := m.Update(tick); next != nil || m.branchInput.Cursor.Blink != before {
				t.Fatal("a tick reached the closed input")
			}
		})
	}
}

func TestBranchInputPaste(t *testing.T) {
	for name, tc := range map[string]struct{ pasted, want string }{
		"one line":           {"feature/x", "feature/x"},
		"shortcuts":          {"q1", "q1"},
		"several lines":      {"first\nsecond\nthird", "first"},
		"crlf":               {"first\r\nsecond", "first"},
		"carriage returns":   {"first\rsecond", "first"},
		"leading line break": {"\n\nfirst\nsecond", "first"},
		"control characters": {"a\x1b\x00b\x7f\u009bc\x07", "abc"},
		"only line breaks":   {"\r\n\n", ""},
	} {
		for _, via := range []string{"terminal", "ctrl+v"} {
			t.Run(name+"/"+via, func(t *testing.T) {
				m := newBranchesModel()
				openBranchInput(t, &m, 'n', "create")
				typeText(&m, "<>")
				m.Update(tea.KeyMsg{Type: tea.KeyLeft})

				msg := bracketedPaste(tc.pasted)
				if via == "ctrl+v" {
					msg = clipboardMsg(tc.pasted)
				}
				if handled, _ := m.HandleInternalMsg(msg); handled {
					t.Fatal("the paste did not reach Update")
				}
				m.Update(msg)
				if got, want := m.branchInput.Value(), "<"+tc.want+">"; got != want {
					t.Fatalf("input = %q, want %q", got, want)
				}
				if !m.branchInputMode || m.running != "" {
					t.Fatal("the paste submitted the input")
				}
			})
		}
	}
}

func TestPasteAfterTheInputClosedIsIgnored(t *testing.T) {
	m := newBranchesModel()
	openBranchInput(t, &m, 'n', "create")
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if cmd := m.Update(clipboardMsg("late")); cmd != nil || strings.Contains(m.branchInput.Value(), "late") {
		t.Fatal("a late paste was not ignored")
	}
}
