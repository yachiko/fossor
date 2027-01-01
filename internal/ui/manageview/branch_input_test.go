package manageview

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/yachiko/fossor/internal/git"
	"github.com/yachiko/fossor/internal/ui/common"
)

func newBranchesModel() Model {
	m := New(nil, git.RepoInfo{Path: "/repo", Branch: "main"})
	m.SetSize(120, 40)
	m.activeTab = TabBranches
	m.branches = []git.BranchInfo{{Name: "main", IsCurrent: true}, {Name: "old-name"}}
	m.branchesLoaded = true
	m.branchCursor = 1
	// Mark the other tabs as loaded so switching to them needs no git client.
	m.commitsLoaded = true
	return m
}

func runeKey(r rune) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}
}

// branchInputFlows lists the keys that open the branch-name input.
var branchInputFlows = []struct {
	name   string
	open   rune
	action string
}{
	{"create", 'n', "create"},
	{"rename", 'r', "rename"},
}

func openBranchInput(t *testing.T, m *Model, key rune, action string) {
	t.Helper()
	m.Update(runeKey(key))
	if !m.branchInputMode || m.branchInputAction != action {
		t.Fatalf("%q did not open the %s input: open=%v action=%q", key, action, m.branchInputMode, m.branchInputAction)
	}
}

func TestBranchInputReceivesGlobalShortcutCharacters(t *testing.T) {
	const name = "fix-q1234567890-nrdDsfp"
	for _, flow := range branchInputFlows {
		t.Run(flow.name, func(t *testing.T) {
			m := newBranchesModel()
			openBranchInput(t, &m, flow.open, flow.action)

			for i, r := range name {
				// The only command typing may return is the cursor blink, which
				// sleeps, so check the state rather than running every command.
				cmd := m.Update(runeKey(r))
				if got, want := m.branchInput.Value(), name[:i+1]; got != want {
					t.Fatalf("after typing %q: input = %q, want %q", r, got, want)
				}
				if m.activeTab != TabBranches || !m.branchInputMode {
					t.Fatalf("typing %q left the input: tab=%d open=%v", r, m.activeTab, m.branchInputMode)
				}
				if r == 'q' && cmd != nil {
					if _, quit := cmd().(common.QuitMsg); quit {
						t.Fatal("typing q quit the app")
					}
				}
			}
		})
	}
}

func TestBranchInputEscCancelsAndStaysOnBranches(t *testing.T) {
	for _, flow := range branchInputFlows {
		t.Run(flow.name, func(t *testing.T) {
			m := newBranchesModel()
			openBranchInput(t, &m, flow.open, flow.action)
			m.Update(runeKey('x'))

			if cmd := m.Update(tea.KeyMsg{Type: tea.KeyEsc}); cmd != nil {
				t.Fatalf("esc produced %T, want no command", cmd())
			}
			if m.branchInputMode || m.branchInput.Focused() {
				t.Fatal("esc did not close the input")
			}
			if m.activeTab != TabBranches {
				t.Fatalf("esc moved to tab %d", m.activeTab)
			}

			// A second esc is a global key again.
			assertSwitchToMain(t, m.Update(tea.KeyMsg{Type: tea.KeyEsc}))
		})
	}
}

func TestBranchInputSuppressesTabAndReloadKeys(t *testing.T) {
	for _, flow := range branchInputFlows {
		for _, key := range []tea.KeyType{tea.KeyTab, tea.KeyShiftTab, tea.KeyCtrlR} {
			t.Run(flow.name+"/"+key.String(), func(t *testing.T) {
				m := newBranchesModel()
				openBranchInput(t, &m, flow.open, flow.action)
				m.Update(runeKey('x'))
				request := m.branchesRequest

				m.Update(tea.KeyMsg{Type: key})
				if m.activeTab != TabBranches || !m.branchInputMode {
					t.Fatalf("key left the input: tab=%d open=%v", m.activeTab, m.branchInputMode)
				}
				if m.branchesRequest != request {
					t.Fatal("key reloaded the branches")
				}
				if got := m.branchInput.Value(); got != "x" {
					t.Fatalf("input = %q, want %q", got, "x")
				}
			})
		}
	}
}

func TestBranchInputEnterSubmits(t *testing.T) {
	for _, flow := range branchInputFlows {
		t.Run(flow.name, func(t *testing.T) {
			m := newBranchesModel()
			openBranchInput(t, &m, flow.open, flow.action)

			if cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter}); cmd != nil || !m.branchInputMode {
				t.Fatal("enter on an empty name must keep the input open")
			}
			m.Update(runeKey('x'))
			if cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter}); cmd == nil {
				t.Fatal("enter did not start the branch command")
			}
			if m.branchInputMode {
				t.Fatal("enter did not close the input")
			}
		})
	}
}

func TestBranchInputSurvivesLosingVerification(t *testing.T) {
	m := newBranchesModel()
	openBranchInput(t, &m, 'n', "create")
	m.SetVerified(false)

	m.Update(runeKey('x'))
	if got := m.branchInput.Value(); got != "x" {
		t.Fatalf("input = %q, want %q", got, "x")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.branchInputMode {
		t.Fatal("esc did not close the input of an unverified repo")
	}
}

func TestGlobalKeysWorkOutsideBranchInput(t *testing.T) {
	t.Run("q quits", func(t *testing.T) {
		m := newBranchesModel()
		cmd := m.Update(runeKey('q'))
		if cmd == nil {
			t.Fatal("q produced no command")
		}
		if msg, ok := cmd().(common.QuitMsg); !ok {
			t.Fatalf("q produced %T, want common.QuitMsg", msg)
		}
	})

	t.Run("esc returns to main", func(t *testing.T) {
		m := newBranchesModel()
		assertSwitchToMain(t, m.Update(tea.KeyMsg{Type: tea.KeyEsc}))
	})

	tabs := []struct {
		name string
		key  tea.KeyMsg
		want int
	}{
		{"1", runeKey('1'), TabStatus},
		{"2", runeKey('2'), TabHistory},
		{"3", runeKey('3'), TabStash},
		{"4", runeKey('4'), TabBranches},
		{"tab", tea.KeyMsg{Type: tea.KeyTab}, TabStatus},
		{"shift+tab", tea.KeyMsg{Type: tea.KeyShiftTab}, TabStash},
	}
	for _, tc := range tabs {
		t.Run(tc.name+" switches tab", func(t *testing.T) {
			m := newBranchesModel()
			m.Update(tc.key)
			if m.activeTab != tc.want {
				t.Fatalf("active tab = %d, want %d", m.activeTab, tc.want)
			}
		})
	}
}

func assertSwitchToMain(t *testing.T, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil {
		t.Fatal("esc produced no command, want common.SwitchToMainMsg")
	}
	if msg := cmd(); msg != (common.SwitchToMainMsg{}) {
		t.Fatalf("esc produced %T, want common.SwitchToMainMsg", msg)
	}
}
