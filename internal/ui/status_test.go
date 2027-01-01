package ui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/yachiko/fossor/internal/git"
	"github.com/yachiko/fossor/internal/ui/common"
)

// instantStatusClear makes clear timers fire as soon as their command runs, so
// tests can collect the real StatusClearMsg and deliver it when they choose.
func instantStatusClear(t *testing.T) {
	t.Helper()
	delay := statusClearDelay
	statusClearDelay = 0
	t.Cleanup(func() { statusClearDelay = delay })
}

// send delivers msg and returns the clear message it scheduled, if any.
func send(a *App, msg tea.Msg) (clearMsg tea.Msg, scheduled bool) {
	_, cmd := a.Update(msg)
	return findClear(cmd)
}

func findClear(cmd tea.Cmd) (tea.Msg, bool) {
	if cmd == nil {
		return nil, false
	}
	switch msg := cmd().(type) {
	case common.StatusClearMsg:
		return msg, true
	case tea.BatchMsg:
		for _, c := range msg {
			if clearMsg, ok := findClear(c); ok {
				return clearMsg, true
			}
		}
	}
	return nil, false
}

// mustSchedule delivers msg and returns the clear message it must schedule.
func mustSchedule(t *testing.T, a *App, msg tea.Msg) tea.Msg {
	t.Helper()
	clearMsg, ok := send(a, msg)
	if !ok {
		t.Fatalf("%#v scheduled no auto-clear", msg)
	}
	return clearMsg
}

// statusLine returns the message line of the status bar, the last but one line
// of both screens, without surrounding padding.
func statusLine(t *testing.T, a *App) string {
	t.Helper()
	lines := strings.Split(a.View(), "\n")
	if len(lines) < 2 {
		t.Fatalf("view has no status bar:\n%s", a.View())
	}
	return strings.TrimSpace(lines[len(lines)-2])
}

func assertStatus(t *testing.T, a *App, want string) {
	t.Helper()
	got := strings.TrimSpace(ansi.Strip(statusLine(t, a)))
	if want == "" && got != "" || !strings.Contains(got, want) {
		t.Errorf("status line = %q, want %q", got, want)
	}
}

// assertProgress checks for progress text with the current spinner frame.
func assertProgress(t *testing.T, a *App, want string) {
	t.Helper()
	assertStatus(t, a, want)
	if got := statusLine(t, a); !strings.Contains(got, a.spinner.View()) {
		t.Errorf("status line = %q, want spinner %q", got, a.spinner.View())
	}
}

// newIdleApp returns an app whose discovery is complete and status bar empty.
func newIdleApp(t *testing.T) *App {
	t.Helper()
	a := newScanningApp(t)
	instantStatusClear(t)
	ch := closedDiscovery()
	a.Update(common.RepoDiscoveredMsg{Repo: git.RepoInfo{Path: "/alpha", Name: "alpha"}, Path: "/alpha", Ch: ch})
	a.Update(common.DiscoveryCompleteMsg{LocalDone: true, Ch: ch})
	clearScan := mustSchedule(t, a, common.DiscoveryCompleteMsg{Complete: true})
	assertStatus(t, a, "Scan complete: 1 repos")
	assertNoSpinner(t, a)
	a.Update(clearScan)
	assertStatus(t, a, "")
	assertNoSpinner(t, a)
	return a
}

func TestStaleClearKeepsNewerMessage(t *testing.T) {
	a := newIdleApp(t)
	clearFetch := mustSchedule(t, a, common.OperationResultMsg{RepoName: "a", Op: "fetch"})
	clearPull := mustSchedule(t, a, common.OperationResultMsg{RepoName: "b", Op: "pull", Err: errors.New("conflict")})

	a.Update(clearFetch)
	assertStatus(t, a, "pull b: conflict")
	a.Update(clearPull)
	assertStatus(t, a, "")
}

func TestStaleClearKeepsRepeatedText(t *testing.T) {
	a := newIdleApp(t)
	result := common.OperationResultMsg{RepoName: "a", Op: "fetch"}
	first := mustSchedule(t, a, result)
	second := mustSchedule(t, a, result)

	a.Update(first)
	assertStatus(t, a, "fetch a: done")
	a.Update(second)
	assertStatus(t, a, "")
}

func TestMessageWithoutAutoClearStaysUntilReplaced(t *testing.T) {
	a := newIdleApp(t)
	clearFetch := mustSchedule(t, a, common.OperationResultMsg{RepoName: "a", Op: "fetch"})
	if _, ok := send(a, common.StatusMsg{Text: "Pulling b..."}); ok {
		t.Error("StatusMsg without AutoClear scheduled a clear")
	}
	a.Update(clearFetch)
	assertStatus(t, a, "Pulling b...")

	clearPull := mustSchedule(t, a, common.OperationResultMsg{RepoName: "b", Op: "pull"})
	assertStatus(t, a, "pull b: done")
	a.Update(clearPull)
	assertStatus(t, a, "")
}

func TestOperationResultStaysVisibleDuringDiscovery(t *testing.T) {
	a := newScanningApp(t)
	instantStatusClear(t)
	ch := closedDiscovery()
	discover := func(name string, local bool) {
		a.Update(common.RepoDiscoveredMsg{Repo: git.RepoInfo{Path: "/" + name, Name: name}, Path: "/" + name, Local: local, Ch: ch})
	}
	assertProgress(t, a, "Scanning... (1 repos found; refreshing 0/1)")

	// Local scan: the message outlives new results and then uncovers the
	// current counts, not those from when it appeared.
	clearPull := mustSchedule(t, a, common.OperationResultMsg{RepoName: "alpha", Op: "pull", Err: errors.New("conflict")})
	discover("beta", true)
	discover("gamma", true)
	assertStatus(t, a, "pull alpha: conflict")
	assertNoSpinner(t, a)
	a.Update(clearPull)
	assertProgress(t, a, "Scanning... (3 repos found; refreshing 0/3)")

	// Remote refresh: same rule across the phase change.
	clearFetch := mustSchedule(t, a, common.StatusMsg{Text: "fetch note", AutoClear: true})
	a.Update(common.DiscoveryCompleteMsg{LocalDone: true, Ch: ch})
	discover("alpha", false)
	discover("beta", false)
	assertStatus(t, a, "fetch note")
	assertNoSpinner(t, a)
	a.Update(clearFetch)
	assertProgress(t, a, "Refreshing remotes: 2/3")
}

func TestStaleClearDuringDiscoveryKeepsProgress(t *testing.T) {
	a := newScanningApp(t)
	instantStatusClear(t)
	clearFetch := mustSchedule(t, a, common.OperationResultMsg{RepoName: "alpha", Op: "fetch"})
	a.Update(clearFetch)
	a.Update(clearFetch)
	assertProgress(t, a, "Scanning... (1 repos found; refreshing 0/1)")
}

func TestManageViewStatusFollowsStaleClearRule(t *testing.T) {
	a := newIdleApp(t)
	a.Update(common.SwitchToManageMsg{Repo: git.RepoInfo{Path: "/alpha", Name: "alpha"}})

	clearFetch := mustSchedule(t, a, common.OperationResultMsg{RepoName: "a", Op: "fetch"})
	clearPull := mustSchedule(t, a, common.OperationResultMsg{RepoName: "b", Op: "pull"})
	a.Update(clearFetch)
	assertStatus(t, a, "pull b: done")
	a.Update(clearPull)
	assertStatus(t, a, "")

	// A bulk tick reaches only the main screen, so the manage view still shows
	// the older result and that result's own timer must clear it.
	clearFetch = mustSchedule(t, a, common.OperationResultMsg{RepoName: "a", Op: "fetch"})
	a.Update(common.BulkOperationTickMsg{Batch: 1, Total: 2, RepoName: "b", Path: "/b", Op: "pull"})
	assertStatus(t, a, "fetch a: done")
	a.Update(clearFetch)
	assertStatus(t, a, "")
	a.Update(common.SwitchToMainMsg{})
	assertStatus(t, a, "pull b done")
}

func TestStaleClearKeepsManageViewOwnMessage(t *testing.T) {
	a := newIdleApp(t)
	a.Update(common.SwitchToManageMsg{Repo: git.RepoInfo{Path: "/alpha", Name: "alpha", Changes: 1}})
	a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("c")})

	clearFetch := mustSchedule(t, a, common.OperationResultMsg{RepoName: "a", Op: "fetch"})
	a.Update(tea.KeyMsg{Type: tea.KeyCtrlD})
	assertStatus(t, a, "commit: empty message")
	a.Update(clearFetch)
	assertStatus(t, a, "commit: empty message")

	// The next application message replaces it and clears normally.
	clearPull := mustSchedule(t, a, common.OperationResultMsg{RepoName: "b", Op: "pull"})
	assertStatus(t, a, "pull b: done")
	a.Update(clearPull)
	assertStatus(t, a, "")
}
