package manageview

import (
	"errors"
	"strings"
	"testing"

	"github.com/yachiko/fossor/internal/git"
)

func TestViewsSanitiseGitErrors(t *testing.T) {
	// OSC and CSI introducers, as 7-bit and C1 controls, plus a bell.
	err := errors.New("boom \x1b]0;t\x07 \x1b[2J \u009b2J end")
	const want = "boom ?]0;t? ?[2J ?2J end"
	change := []git.ChangeInfo{{Unstaged: 'M', DestinationPath: "f"}}

	tests := []struct {
		name string
		tab  int
		set  func(*Model)
	}{
		{"changes", TabStatus, func(m *Model) { m.changesErr = err }},
		{"diff", TabStatus, func(m *Model) { m.changes, m.diffErr = change, err }},
		{"last action", TabStatus, func(m *Model) { m.lastAction, m.lastErr = "pull", err }},
		{"history", TabHistory, func(m *Model) { m.commitsErr = err }},
		{"stash list", TabStash, func(m *Model) { m.stashErr = err }},
		{"stash diff", TabStash, func(m *Model) {
			m.stashEntries, m.stashDiffErr = []git.StashInfo{{Ref: "stash@{0}"}}, err
		}},
		{"branches", TabBranches, func(m *Model) { m.branchesErr = err }},
		{"status: refresh", TabStatus, func(m *Model) {
			m.HandleInternalMsg(repoRefreshedMsg{err: err, path: "/repo"})
		}},
		{"status: remote", TabStatus, func(m *Model) {
			m.HandleInternalMsg(remoteLoadedMsg{err: err, path: "/repo"})
		}},
		{"status: staged diff", TabStatus, func(m *Model) {
			m.mode = modeCommit
			m.HandleInternalMsg(stagedDiffLoadedMsg{err: err, path: "/repo"})
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := New(nil, git.RepoInfo{Path: "/repo"}, true)
			m.SetSize(160, 40)
			m.activeTab = tt.tab
			tt.set(&m)
			view := m.View()
			if !strings.Contains(view, want) {
				t.Errorf("view does not contain %q:\n%q", want, view)
			}
			for _, raw := range []string{"\x1b]", "\x1b[2J", "\x07", "\u009b"} {
				if strings.Contains(view, raw) {
					t.Errorf("view contains raw control sequence %q", raw)
				}
			}
		})
	}
}
