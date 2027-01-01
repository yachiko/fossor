package manageview

import (
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// actionInputs lists the keys that open the input of an action.
var actionInputs = map[rune]string{'m': "merge", 'k': "cherry-pick"}

func TestActionInputsAreListed(t *testing.T) {
	for _, action := range AllActions() {
		if name := actionInputs[[]rune(action.Key)[0]]; action.NeedsInput != (name == action.Name) {
			t.Errorf("%s: NeedsInput = %v, listed as %q", action.Name, action.NeedsInput, name)
		}
	}
}

func openActionInput(t *testing.T, key rune) *Model {
	t.Helper()
	m := newConfirmModel(TabStatus)
	m.Repo.Branch = "side" // merge is not offered on the default branch
	m.Update(runeKey(key))
	if m.mode != modeInput {
		t.Fatalf("%q did not open an input", key)
	}
	return &m
}

func TestActionInputShowsItsOwnKeys(t *testing.T) {
	for key, action := range actionInputs {
		m := openActionInput(t, key)
		view := m.View()
		assertShown(t, view, "enter "+action, "esc cancel")
		for _, gone := range []string{"esc back", "q quit", "tab switch", "x discard", "↑↓ files"} {
			if strings.Contains(view, gone) {
				t.Errorf("%s: %q is advertised while it types into the input", action, gone)
			}
		}
		m.Update(tea.KeyMsg{Type: tea.KeyEsc})
		assertShown(t, m.View(), "esc back", "q quit", "x discard")
	}
}

func TestActionInputPaste(t *testing.T) {
	for key := range actionInputs {
		for pasted, want := range map[string]string{
			"abc123":                 "abc123",
			"\r\nabc123\r\ndef456":   "abc123",
			"abc123\rdef456":         "abc123",
			"abc\x1b123\n\ndef456\n": "abc123",
		} {
			for _, msg := range []tea.Msg{bracketedPaste(pasted), clipboardMsg(pasted)} {
				m := openActionInput(t, key)
				m.Update(msg)
				if got := m.textInput.Value(); got != want || m.mode != modeInput {
					t.Errorf("%q: pasting %q as %T: input = %q, want %q", key, pasted, msg, got, want)
				}
			}
		}
	}
}

func TestCommitEditorPasteKeepsLineBreaks(t *testing.T) {
	const want = "subject\n\nbody one\nbody two"
	for _, lineBreak := range []string{"\n", "\r", "\r\n"} {
		pasted := strings.ReplaceAll(want, "\n", lineBreak)
		for _, msg := range []tea.Msg{bracketedPaste(pasted), clipboardMsg(pasted)} {
			m := newConfirmModel(TabStatus)
			m.mode = modeCommit
			m.commitInput.Focus()
			m.Update(msg)
			if m.mode != modeCommit {
				t.Fatal("the paste submitted the message")
			}
			got := execArgs(t, &m, m.Update(ctrlD))
			if !reflect.DeepEqual(got, [][]string{gitCall("commit", "-m", want)}) {
				t.Errorf("line breaks %q as %T: ran %q", lineBreak, msg, got)
			}
		}
	}
}
