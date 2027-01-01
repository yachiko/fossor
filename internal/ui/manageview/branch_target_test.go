package manageview

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/yachiko/fossor/internal/git"
)

func reloadBranches(m *Model, names ...string) {
	var branches []git.BranchInfo
	for _, name := range names {
		branches = append(branches, git.BranchInfo{Name: name, IsCurrent: name == "main"})
	}
	m.HandleInternalMsg(branchesLoadedMsg{path: "/repo", request: m.branchesRequest, branches: branches})
}

func typeText(m *Model, text string) {
	for _, r := range text {
		m.Update(runeKey(r))
	}
}

func TestBranchActionsKeepTheirTargetWhenTheListIsReordered(t *testing.T) {
	enter := tea.KeyMsg{Type: tea.KeyEnter}
	for _, tc := range []struct {
		name         string
		open, accept tea.KeyMsg
		text         string
		want         []string
	}{
		{"rename", runeKey('r'), enter, "new", gitCall("branch", "-m", "--", "feature", "new")},
		{"force delete", runeKey('D'), runeKey('y'), "", gitCall("branch", "-D", "--", "feature")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newConfirmModel(TabBranches) // the cursor is on "feature"
			m.Update(tc.open)
			reloadBranches(&m, "main", "other", "feature")
			typeText(&m, tc.text)
			if got := execArgs(t, &m, m.Update(tc.accept)); !reflect.DeepEqual(got, [][]string{tc.want}) {
				t.Fatalf("commands = %q, want %q", got, tc.want)
			}
		})
		t.Run(tc.name+" of a gone branch", func(t *testing.T) {
			m := newConfirmModel(TabBranches)
			m.Update(tc.open)
			reloadBranches(&m, "main", "other")
			typeText(&m, tc.text)
			m.Update(tc.accept) // its command ends the message
			if calls := *m.Git.(fakeStashGit).calls; m.running != "" || len(calls) != 0 {
				t.Fatalf("ran %q %q for a branch that is gone", m.running, calls)
			}
			if m.branchInputMode || m.mode != modeNormal {
				t.Fatal("the input or prompt stayed open")
			}
			if want := "branch feature no longer exists: " + tc.name + " cancelled"; !strings.Contains(m.View(), want) {
				t.Fatalf("view does not say %q:\n%s", want, m.View())
			}
		})
	}
}

// The branch to rename does not depend on the selection at all.
func TestRenameIgnoresTheCursor(t *testing.T) {
	m := newConfirmModel(TabBranches)
	m.Update(runeKey('r'))
	m.branchCursor = 2
	typeText(&m, "new")
	want := [][]string{gitCall("branch", "-m", "--", "feature", "new")}
	if got := execArgs(t, &m, m.Update(tea.KeyMsg{Type: tea.KeyEnter})); !reflect.DeepEqual(got, want) {
		t.Fatalf("commands = %q, want %q", got, want)
	}
}

// A failed reload leaves no list to check against; Git then decides.
func TestRenameRunsWhenTheReloadFailed(t *testing.T) {
	m := newConfirmModel(TabBranches)
	m.Update(runeKey('r'))
	m.HandleInternalMsg(branchesLoadedMsg{path: "/repo", err: errors.New("broken")})
	typeText(&m, "new")
	want := [][]string{gitCall("branch", "-m", "--", "feature", "new")}
	if got := execArgs(t, &m, m.Update(tea.KeyMsg{Type: tea.KeyEnter})); !reflect.DeepEqual(got, want) {
		t.Fatalf("commands = %q, want %q", got, want)
	}
}

// Switch and safe delete act at once, on the selection: it must not slide to
// another branch in the moment before the key.
func TestBranchSelectionFollowsTheBranch(t *testing.T) {
	for key, want := range map[rune][]string{
		's': gitCall("switch", "--", "feature"),
		'd': gitCall("branch", "-d", "--", "feature"),
	} {
		m := newConfirmModel(TabBranches)
		reloadBranches(&m, "main", "other", "feature")
		if got := execArgs(t, &m, m.Update(runeKey(key))); !reflect.DeepEqual(got, [][]string{want}) {
			t.Errorf("%q: commands = %q, want %q", key, got, want)
		}
	}

	m := newConfirmModel(TabBranches)
	m.branchCursor = 2
	reloadBranches(&m, "main")
	if m.branchCursor != 0 {
		t.Errorf("cursor = %d after its branch and the end of the list went away, want 0", m.branchCursor)
	}
}
