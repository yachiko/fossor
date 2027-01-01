package manageview

import (
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/cursor"
	tea "github.com/charmbracelet/bubbletea"
)

func TestUnusableBranchNameKeepsTheInputOpen(t *testing.T) {
	enter := tea.KeyMsg{Type: tea.KeyEnter}
	for _, tc := range []struct {
		name, want string
		open       rune
		typed      string
	}{
		{"create empty", "type a branch name first", 'n', ""},
		{"create blank", "type a branch name first", 'n', "  "},
		{"rename empty", "type a branch name first", 'r', ""},
		{"rename unchanged", "the branch is already called feature", 'r', " feature "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newConfirmModel(TabBranches)
			m.Update(runeKey(tc.open))
			typeText(&m, tc.typed)
			if cmd := m.Update(enter); cmd != nil || m.running != "" {
				t.Fatal("ran a command")
			}
			if !m.branchInputMode {
				t.Fatal("the input closed")
			}
			m.Update(cursor.BlinkMsg{})
			assertShown(t, m.View(), tc.want)

			m.Update(runeKey('x'))
			if strings.Contains(m.View(), tc.want) {
				t.Fatal("the message stayed while the name was being corrected")
			}
			m.Update(tea.KeyMsg{Type: tea.KeyCtrlU})
			m.Update(enter)
			m.Update(tea.KeyMsg{Type: tea.KeyEsc})
			if strings.Contains(m.View(), "branch name first") {
				t.Fatal("the message outlived the input")
			}
		})
	}
}

// Git judges every other name. None of them may be taken for an option, and the
// refusal must be readable.
func TestRefusedBranchNamesShowGitsReason(t *testing.T) {
	m, run := actionRepo(t)
	run("branch", "side")
	run("branch", "taken")
	before := run("for-each-ref")

	submit := func(key rune, name string) string {
		t.Helper()
		selectBranch(t, m, "side")
		m.Update(runeKey(key))
		m.Update(bracketedPaste(name))
		m.HandleInternalMsg(runExec(t, m.Update(tea.KeyMsg{Type: tea.KeyEnter})))
		return m.View()
	}
	for _, name := range []string{"a..b", "a.lock", "a b", "-D", "-f", "--list", "--force", "--end-of-options"} {
		for _, key := range []rune{'n', 'r'} {
			assertShown(t, submit(key, name), "fatal: '"+name+"' is not a valid branch name")
		}
	}
	for _, key := range []rune{'n', 'r'} {
		assertShown(t, submit(key, "taken"), "fatal: a branch named 'taken' already exists")
	}
	if after := run("for-each-ref"); after != before {
		t.Fatalf("refs changed from\n%s\nto\n%s", before, after)
	}

	submit('n', "one\ntwo")
	submit('r', "re\x1bnamed\n--force")
	if got, want := run("for-each-ref", "--format=%(refname:short)", "refs/heads"), "main\none\nrenamed\ntaken"; got != want {
		t.Fatalf("branches = %q, want %q", got, want)
	}
}
