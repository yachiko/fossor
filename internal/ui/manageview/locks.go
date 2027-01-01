package manageview

import (
	"errors"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/yachiko/fossor/internal/git"
)

// lockKey looks for lock files on the Status tab. It works on unverified repos
// too: a leftover lock can be what keeps a repo from being verified.
const lockKey = "L"

// Both are notices: see status.go.
const (
	lockScanNotice   = "looking for lock files..."
	locksFoundNotice = "lock files found: press " + lockKey + " on the Status tab to review them"
)

type locksFoundMsg struct {
	locks   []git.LockFile
	err     error
	session uint64
	path    string
	request uint64
}

type locksRemovedMsg struct {
	results []git.LockRemoval
	session uint64
	path    string
}

func (m *Model) findLocks() tea.Cmd {
	ctx, path := m.ctx, m.Repo.Path
	m.locksRequest++
	request, session := m.locksRequest, m.sessionID
	m.clearMessage() // it would hide the notice
	m.notice = lockScanNotice
	return func() tea.Msg {
		locks, err := git.FindLocks(ctx, path)
		return locksFoundMsg{locks: locks, err: loadError(ctx, err), session: session, path: path, request: request}
	}
}

func (m *Model) handleLocksFound(msg locksFoundMsg) {
	m.notice = ""
	if msg.err != nil {
		m.reportLoadError("lock files", msg.err)
		return
	}
	m.dropLoadError("lock files")
	switch {
	case len(msg.locks) == 0:
		m.notify("no lock files found")
	case m.mode != modeNormal || m.activeTab != TabStatus || m.running != "":
		// The user moved on during the scan. A prompt now would take a key meant
		// for something else as its answer, or offer the lock of a running action.
		m.notice = locksFoundNotice
	default:
		m.askConfirm(lockConfirmation(msg.locks, time.Now()))
	}
}

func lockConfirmation(locks []git.LockFile, now time.Time) confirmation {
	youngest := locks[0].ModTime
	held, unknown := 0, 0
	for _, lock := range locks {
		if lock.ModTime.After(youngest) {
			youngest = lock.ModTime
		}
		switch lock.Holder {
		case git.LockHolderLive:
			held++
		case git.LockHolderUnknown:
			unknown++
		}
	}

	age := shortAge(now.Sub(youngest)) + " old"
	c := confirmation{verb: "Remove 1 lock", target: locks[0].Name}
	if len(locks) > 1 {
		c = confirmation{verb: fmt.Sprintf("Remove %d locks", len(locks))}
		age = "youngest " + age
	}
	c.detail = ", " + age
	if held > 0 {
		c.detail += fmt.Sprintf(", %d in use (kept)", held)
	}
	if unknown > 0 {
		c.detail += ", cannot check holder"
	}
	if held+unknown == 0 {
		c.detail += ", no live holder"
	}
	c.accept = func(m *Model) tea.Cmd { return m.removeLocks(locks) }
	return c
}

func (m *Model) removeLocks(locks []git.LockFile) tea.Cmd {
	ctx, path, session := m.ctx, m.Repo.Path, m.sessionID
	return func() tea.Msg {
		return locksRemovedMsg{results: git.RemoveLocks(ctx, path, locks), session: session, path: path}
	}
}

func (m *Model) handleLocksRemoved(msg locksRemovedMsg) tea.Cmd {
	summary, complete := lockSummary(msg.results)
	var err error
	if !complete {
		err = errors.New(summary)
	}
	m.showResult("remove locks", summary, err)
	return m.refreshAfterAction()
}

// lockSummary describes the outcome on one line, grouping the locks left alone
// by reason. complete is false when there are any.
func lockSummary(results []git.LockRemoval) (summary string, complete bool) {
	var removed []string
	var reasons []string
	skipped := make(map[string][]string)
	for _, r := range results {
		if r.Err == nil {
			removed = append(removed, r.Lock.Name)
			continue
		}
		reason := r.Err.Error()
		if _, ok := skipped[reason]; !ok {
			reasons = append(reasons, reason)
		}
		skipped[reason] = append(skipped[reason], r.Lock.Name)
	}

	var parts []string
	if len(removed) > 0 {
		parts = append(parts, "removed "+nameOrCount(removed))
	}
	for _, reason := range reasons {
		parts = append(parts, "skipped "+nameOrCount(skipped[reason])+" ("+reason+")")
	}
	return strings.Join(parts, "; "), len(reasons) == 0
}

func nameOrCount(names []string) string {
	if len(names) == 1 {
		return truncateMiddle(names[0], 40)
	}
	return fmt.Sprintf("%d locks", len(names))
}

// shortAge renders d in its largest whole unit.
func shortAge(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", max(0, int(d.Seconds())))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// lockHint is a line pointing at lockKey when err is Git refusing to run because
// of a lock file, and "" otherwise.
func lockHint(err error) string {
	if err == nil || !git.LooksLikeLockError(err.Error()) {
		return ""
	}
	return "  " + enabledKeyStyle.Render(lockKey) + disabledStyle.Render(" checks lock files") + "\n"
}
