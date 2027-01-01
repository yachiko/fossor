package manageview

import (
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/yachiko/fossor/internal/git"
)

// The status line shows, in this order: the running action, the note of the
// branch-name input, the latest message, the notice.
//
// A message reports an event and expires. It comes from the view (notify) or
// from the application (SetStatus), which clears its own after a while. Neither
// side's timer removes what the other side showed later. A notice describes a
// state and stays until the view knows that it ended.

// statusDuration is how long a message of the view is shown, the same as for
// those of the application.
const statusDuration = 3 * time.Second

type statusExpiredMsg struct{ session, seq uint64 }

// notify shows a message that expires. Update and HandleInternalMsg start its
// timer, so it must only be called from there.
func (m *Model) notify(text string) {
	m.statusSeq++
	m.statusMsg, m.statusIsOwn, m.statusTimerDue = text, true, true
}

// SetStatus shows a message of the application. An empty one ends the previous
// message of the application, if it is still on display.
func (m *Model) SetStatus(text string) {
	if text == "" && m.statusIsOwn {
		return
	}
	m.clearMessage()
	m.statusMsg = text
}

func (m *Model) clearMessage() {
	m.statusSeq++
	m.statusMsg, m.statusIsOwn, m.statusTimerDue = "", false, false
}

// statusTimer returns the command that ends a message shown since the last call,
// or nil.
func (m *Model) statusTimer() tea.Cmd {
	if !m.statusTimerDue {
		return nil
	}
	m.statusTimerDue = false
	expired := statusExpiredMsg{session: m.sessionID, seq: m.statusSeq}
	return tea.Tick(statusDuration, func(time.Time) tea.Msg { return expired })
}

// reportLoadError says on the status line, in the line that explains it best,
// why a load without a panel of its own failed. An error of several lines is
// also shown in full in place of the last action's result, unless that is an
// error itself: the user may still have to act on it.
func (m *Model) reportLoadError(load string, err error) {
	lines, omitted := git.ErrorLines(err, 1)
	if len(lines) == 0 {
		lines = []string{"failed"}
	}
	m.notify(load + ": " + lines[0])
	m.dropLoadError(load)
	if omitted > 0 && (m.lastErr == nil || m.failedLoad != "") {
		m.showResult(load, "", err)
		m.failedLoad = load
	}
}

// dropLoadError removes what reportLoadError left of an earlier failure of load.
func (m *Model) dropLoadError(load string) {
	if m.failedLoad == load {
		m.showResult("", "", nil)
	}
}
