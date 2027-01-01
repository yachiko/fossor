package manageview

import (
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/yachiko/fossor/internal/git"
)

var ctrlD = tea.KeyMsg{Type: tea.KeyCtrlD}

// ownMessages lists the ways the view comes to show a message of its own. Each
// returns the command of the step that showed it.
var ownMessages = []struct {
	name, want string
	tab        int
	show       func(*Model) tea.Cmd
}{
	{"empty commit message", "commit: empty message", TabStatus, func(m *Model) tea.Cmd {
		m.mode = modeCommit
		return m.Update(ctrlD)
	}},
	{"missing input", "cherry-pick: input required", TabStatus, func(m *Model) tea.Cmd {
		m.Update(runeKey('k'))
		return m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	}},
	{"conflict", conflictRefusal, TabStatus, func(m *Model) tea.Cmd {
		m.changes = []git.ChangeInfo{{Staged: 'U', Unstaged: 'U', DestinationPath: "a.go"}}
		return m.Update(runeKey('x'))
	}},
	{"failed refresh", "refresh: broken", TabStatus, func(m *Model) tea.Cmd {
		return handle(m, repoRefreshedMsg{err: errors.New("broken"), path: "/repo"})
	}},
	{"failed remote query", "remote: broken", TabStatus, func(m *Model) tea.Cmd {
		return handle(m, remoteLoadedMsg{err: errors.New("broken"), path: "/repo"})
	}},
	{"failed staged diff", "staged diff: broken", TabStatus, func(m *Model) tea.Cmd {
		m.mode = modeCommit
		return handle(m, stagedDiffLoadedMsg{err: errors.New("broken"), path: "/repo"})
	}},
	{"failed lock scan", "lock files: broken", TabStatus, func(m *Model) tea.Cmd {
		return handle(m, locksFoundMsg{err: errors.New("broken"), path: "/repo"})
	}},
	{"no locks", "no lock files found", TabStatus, func(m *Model) tea.Cmd {
		return handle(m, locksFoundMsg{path: "/repo"})
	}},
	{"stash of the prompt is gone", "drop cancelled", TabStash, func(m *Model) tea.Cmd {
		m.Update(runeKey('d'))
		return handle(m, stashInfoMsg{path: "/repo"})
	}},
	{"branch of the prompt is gone", "force delete cancelled", TabBranches, func(m *Model) tea.Cmd {
		m.Update(runeKey('D'))
		m.branches = m.branches[:1]
		return m.Update(runeKey('y'))
	}},
}

func handle(m *Model, msg tea.Msg) tea.Cmd {
	_, cmd := m.HandleInternalMsg(msg)
	return cmd
}

// expiry runs cmd on a fake clock and returns the message that ends a status.
func expiry(t *testing.T, cmd tea.Cmd) (statusExpiredMsg, time.Duration) {
	t.Helper()
	if cmd == nil {
		t.Fatal("no timer was started")
	}
	start := time.Now()
	expired, ok := cmd().(statusExpiredMsg)
	if !ok {
		t.Fatal("the command is not the timer of the status line")
	}
	return expired, time.Since(start)
}

func TestOwnMessagesExpire(t *testing.T) {
	for _, tc := range ownMessages {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := newConfirmModel(tc.tab)
				cmd := tc.show(&m)
				assertShown(t, m.View(), tc.want)
				expired, after := expiry(t, cmd)
				if after != statusDuration {
					t.Errorf("shown for %s, want %s", after, statusDuration)
				}
				if handled, next := m.HandleInternalMsg(expired); !handled || next != nil {
					t.Errorf("expiry: handled = %v, next = %v", handled, next != nil)
				}
				if view := m.View(); strings.Contains(view, tc.want) {
					t.Errorf("%q is still shown:\n%s", tc.want, view)
				}
			})
		})
	}
}

func TestStaleTimersClearNothingNewer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newConfirmModel(TabStatus)
		m.mode = modeCommit
		first, _ := expiry(t, m.Update(ctrlD))
		second, _ := expiry(t, m.Update(ctrlD)) // the same text again
		m.HandleInternalMsg(first)
		assertShown(t, m.View(), "commit: empty message")

		m.SetStatus("") // the timer of an earlier message of the application
		assertShown(t, m.View(), "commit: empty message")

		m.SetStatus("fetch other: done")
		m.HandleInternalMsg(second)
		assertShown(t, m.View(), "fetch other: done")
		m.SetStatus("")
		if m.statusText() != "" {
			t.Errorf("the application cannot clear its own message: %q", m.statusText())
		}

		// The view was closed and opened again meanwhile.
		reopened := newConfirmModel(TabStatus)
		reopened.sessionID = 1
		reopened.mode = modeCommit
		reopened.Update(ctrlD)
		reopened.HandleInternalMsg(first)
		assertShown(t, reopened.View(), "commit: empty message")
	})
}

func TestNoticesStayWhileTheyAreTrue(t *testing.T) {
	m := newConfirmModel(TabStatus)
	m.SetStatus("fetch other: done")
	m.Update(runeKey('L'))
	assertShown(t, m.View(), lockScanNotice)
	m.activeTab = TabStash
	locks := locksFoundMsg{locks: []git.LockFile{{Name: "index.lock"}}, path: "/repo", request: 1}
	if cmd := handle(&m, locks); cmd != nil {
		t.Error("a timer was started for a notice")
	}
	assertShown(t, m.View(), locksFoundNotice)

	// Messages are shown on top of it and give it back.
	m.SetStatus("fetch other: done")
	assertShown(t, m.View(), "fetch other: done")
	m.SetStatus("")
	assertShown(t, m.View(), locksFoundNotice)
	m.notify("own")
	m.HandleInternalMsg(statusExpiredMsg{seq: m.statusSeq})
	assertShown(t, m.View(), locksFoundNotice)

	// The end of an action may have removed the locks.
	m.Git = reloadGit{}
	m.HandleInternalMsg(execFinishedMsg{action: "stage all"})
	if m.statusText() != "" {
		t.Errorf("the notice outlived the action: %q", m.statusText())
	}
}
