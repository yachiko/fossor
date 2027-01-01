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

// failedPull is an error, as opposed to the informational messages below.
var failedPull = common.OperationResultMsg{RepoName: "alpha", Op: "pull", Err: errors.New("conflict")}

func TestScanCompleteWaitsForError(t *testing.T) {
	a := newScanningApp(t)
	instantStatusClear(t)
	ch := closedDiscovery()
	a.Update(common.RepoDiscoveredMsg{Repo: git.RepoInfo{Path: "/alpha", Name: "alpha"}, Path: "/alpha", Ch: ch})
	a.Update(common.DiscoveryCompleteMsg{LocalDone: true, Ch: ch})

	clearError := mustSchedule(t, a, failedPull)
	if _, ok := send(a, common.DiscoveryCompleteMsg{Complete: true}); ok {
		t.Error("a message that is not shown yet scheduled its clear")
	}
	assertExactStatus(t, a, "pull alpha: conflict")

	// It then gets a display time of its own.
	clearScan := mustSchedule(t, a, clearError)
	assertExactStatus(t, a, "Scan complete: 1 repos")
	a.Update(clearError)
	assertExactStatus(t, a, "Scan complete: 1 repos")
	a.Update(clearScan)
	assertExactStatus(t, a, "")
}

func TestErrorReplacesAnyMessage(t *testing.T) {
	a := newIdleApp(t)
	clearInfo := mustSchedule(t, a, common.OperationResultMsg{RepoName: "db", Op: "fetch"})
	clearFirst := mustSchedule(t, a, failedPull)
	assertExactStatus(t, a, "pull alpha: conflict")

	// The newer error also drops what waited for the older one.
	a.Update(common.StatusMsg{Text: "waiting", AutoClear: true})
	clearSecond := mustSchedule(t, a, common.OperationResultMsg{RepoName: "web", Op: "fetch", Err: errors.New("offline")})
	for _, stale := range []tea.Msg{clearInfo, clearFirst} {
		if _, ok := send(a, stale); ok {
			t.Error("a stale clear showed another message")
		}
		assertExactStatus(t, a, "fetch web: offline")
	}
	a.Update(clearSecond)
	assertExactStatus(t, a, "")
}

func TestOnlyLatestMessageWaitsForError(t *testing.T) {
	a := newIdleApp(t)
	clearError := mustSchedule(t, a, failedPull)
	a.Update(common.StatusMsg{Text: "Pulling alpha..."})
	a.Update(common.OperationResultMsg{RepoName: "alpha", Op: "pull"})
	assertExactStatus(t, a, "pull alpha: conflict")
	clearPull := mustSchedule(t, a, clearError)
	assertExactStatus(t, a, "pull alpha: done")
	a.Update(clearPull)
	assertExactStatus(t, a, "")
}

func TestProgressMessageWaitingForErrorStaysUntilReplaced(t *testing.T) {
	a := newIdleApp(t)
	clearError := mustSchedule(t, a, failedPull)
	a.Update(common.StatusMsg{Text: "Pulling alpha..."})
	if _, ok := send(a, clearError); ok {
		t.Error("message without AutoClear scheduled a clear")
	}
	assertExactStatus(t, a, "Pulling alpha...")
	mustSchedule(t, a, common.OperationResultMsg{RepoName: "alpha", Op: "pull"})
	assertExactStatus(t, a, "pull alpha: done")
}

// A failed bulk operation is an error too, and an error cannot stay forever.
func TestErrorSources(t *testing.T) {
	failedTick := common.BulkOperationTickMsg{Batch: 1, Total: 1, RepoName: "web", Path: "/web", Op: "pull", Err: errors.New("offline")}
	okTick := common.BulkOperationTickMsg{Batch: 1, Total: 1, RepoName: "web", Path: "/web", Op: "pull"}
	for _, tc := range []struct {
		name string
		msg  tea.Msg
		held bool
	}{
		{"failed bulk", failedTick, true},
		{"successful bulk", okTick, false},
		{"error message without auto-clear", common.StatusMsg{Text: "broken", Severity: common.Error}, true},
		{"plain message", common.StatusMsg{Text: "note", AutoClear: true}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newIdleApp(t)
			mustSchedule(t, a, tc.msg)
			a.Update(common.StatusMsg{Text: "later"})
			if got := !strings.Contains(statusLine(t, a), "later"); got != tc.held {
				t.Errorf("status line = %q, later message held back = %v, want %v", statusLine(t, a), got, tc.held)
			}
		})
	}
}

// pressUnused presses a key without any effect of its own on either screen.
func pressUnused(a *App) (clearMsg tea.Msg, scheduled bool) {
	return send(a, tea.KeyMsg{Type: tea.KeyF12})
}

func TestKeyPressAcknowledgesError(t *testing.T) {
	a := newIdleApp(t)
	clearError := mustSchedule(t, a, failedPull)
	pressUnused(a)
	assertExactStatus(t, a, "pull alpha: conflict")

	// A retry is visible at once, and the old error's timer leaves it alone.
	a.Update(common.StatusMsg{Text: "Pulling alpha..."})
	assertExactStatus(t, a, "Pulling alpha...")
	a.Update(clearError)
	assertExactStatus(t, a, "Pulling alpha...")

	// The next error is protected again, until the next key press.
	mustSchedule(t, a, failedPull)
	a.Update(common.StatusMsg{Text: "note"})
	assertExactStatus(t, a, "pull alpha: conflict")
	pressUnused(a)
	assertExactStatus(t, a, "note")
}

func TestAcknowledgedErrorStillExpires(t *testing.T) {
	a := newIdleApp(t)
	clearError := mustSchedule(t, a, failedPull)
	pressUnused(a)
	a.Update(clearError)
	assertExactStatus(t, a, "")
}

func TestScanCompleteReplacesAcknowledgedError(t *testing.T) {
	a := newScanningApp(t)
	instantStatusClear(t)
	mustSchedule(t, a, failedPull)
	pressUnused(a)
	mustSchedule(t, a, common.DiscoveryCompleteMsg{Complete: true})
	assertExactStatus(t, a, "Scan complete: 1 repos")
}

func TestKeyPressShowsWaitingMessageAndStillActs(t *testing.T) {
	a := newIdleApp(t)
	clearError := mustSchedule(t, a, failedPull)
	a.Update(common.StatusMsg{Text: "older", AutoClear: true})
	a.Update(common.StatusMsg{Text: "latest", AutoClear: true})

	_, cmd := a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	assertExactStatus(t, a, "latest")
	var clearLatest tea.Msg
	quit := false
	for _, msg := range collect(cmd) {
		switch msg.(type) {
		case common.StatusClearMsg:
			clearLatest = msg
		case common.QuitMsg:
			quit = true
		}
	}
	if clearLatest == nil || !quit {
		t.Fatalf("clear scheduled = %v, key handled = %v, want both", clearLatest != nil, quit)
	}
	a.Update(clearError)
	assertExactStatus(t, a, "latest")
	a.Update(clearLatest)
	assertExactStatus(t, a, "")
}

func TestManageViewKeyAcknowledgesOnlyErrorsShownThere(t *testing.T) {
	open := func(t *testing.T) *App {
		a := newIdleApp(t)
		a.Update(common.SwitchToManageMsg{Repo: git.RepoInfo{Path: "/alpha", Name: "alpha"}})
		return a
	}
	t.Run("shown", func(t *testing.T) {
		a := open(t)
		mustSchedule(t, a, failedPull)
		a.Update(common.StatusMsg{Text: "note"})
		assertExactStatus(t, a, "pull alpha: conflict")
		pressUnused(a)
		assertExactStatus(t, a, "note")
	})
	t.Run("main screen only", func(t *testing.T) {
		a := open(t)
		mustSchedule(t, a, tick(1, 1, "pull", "web", errors.New("offline")))
		pressUnused(a)
		a.Update(common.StatusMsg{Text: "note"})
		a.Update(common.SwitchToMainMsg{})
		assertExactStatus(t, a, "Bulk pull complete: 0 ok, 1 failed (web)")
		pressUnused(a)
		assertExactStatus(t, a, "note")
	})
	t.Run("shown before the view opened", func(t *testing.T) {
		a := newIdleApp(t)
		mustSchedule(t, a, failedPull)
		a.Update(common.SwitchToManageMsg{Repo: git.RepoInfo{Path: "/alpha", Name: "alpha"}})
		pressUnused(a)
		a.Update(common.StatusMsg{Text: "note"})
		a.Update(common.SwitchToMainMsg{})
		assertExactStatus(t, a, "pull alpha: conflict")
	})
}
