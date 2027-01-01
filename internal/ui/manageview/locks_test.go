package manageview

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/yachiko/fossor/internal/git"
)

const lockErrorText = "fatal: Unable to create '/repo/.git/index.lock': File exists.: exit status 128"

// newLockModel opens the manage view on a real repository whose verification
// failed, which is when L is needed.
func newLockModel(t *testing.T) (m *Model, lock string) {
	t.Helper()
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	repo := git.RepoInfo{Path: dir, Status: git.StatusError, Error: errors.New("get status: failed")}
	model := NewWithCoordinator(git.NewExecGit(), repo, false, nil, 7)
	model.SetContext(context.Background(), 7)
	model.SetSize(120, 40)
	return &model, filepath.Join(dir, ".git", "index.lock")
}

func createLock(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0644); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-12 * time.Minute)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
}

// scan presses L and delivers the result of the scan.
func scan(t *testing.T, m *Model) {
	t.Helper()
	cmd := m.Update(runeKey('L'))
	if cmd == nil {
		t.Fatal("L did nothing")
	}
	if m.mode != modeNormal {
		t.Fatal("L opened a prompt before the scan finished")
	}
	if handled, next := m.HandleInternalMsg(cmd()); !handled || (next != nil) != m.statusIsOwn {
		t.Fatalf("scan result: handled = %v, next = %v", handled, next) // only a message needs a timer
	}
}

func TestLockKeyWithoutLocksOnlyReports(t *testing.T) {
	m, _ := newLockModel(t)
	scan(t, m)
	if m.mode != modeNormal || !strings.Contains(m.View(), "no lock files found") {
		t.Fatalf("mode = %d, status = %q", m.mode, m.statusMsg)
	}
}

func TestLockKeyRemovesOnYes(t *testing.T) {
	m, lock := newLockModel(t)
	createLock(t, lock)
	scan(t, m)
	if view := m.View(); m.mode != modeConfirm || !strings.Contains(view, `Remove 1 lock "index.lock", 12m old, `) {
		t.Fatalf("no prompt:\n%s", view)
	}

	cmd := m.Update(runeKey('y'))
	if cmd == nil {
		t.Fatal("y did nothing")
	}
	_, refresh := m.HandleInternalMsg(cmd())
	if _, err := os.Stat(lock); !os.IsNotExist(err) {
		t.Fatalf("lock still exists: %v", err)
	}
	if !strings.Contains(m.View(), "remove locks: removed index.lock") {
		t.Fatalf("result is not shown:\n%s", m.View())
	}

	var got []string
	if refresh == nil {
		t.Fatal("removal did not refresh the repo")
	}
	for _, c := range refresh().(tea.BatchMsg) {
		got = append(got, reflect.TypeOf(c()).Name())
	}
	if want := []string{"repoRefreshedMsg", "stashInfoMsg", "changesLoadedMsg"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("refresh = %v, want %v", got, want)
	}
}

func TestLockPromptCancelsOnAnyOtherKey(t *testing.T) {
	for _, key := range []tea.KeyMsg{runeKey('n'), runeKey('L'), runeKey('q'), {Type: tea.KeyEsc}, {Type: tea.KeyEnter}} {
		m, lock := newLockModel(t)
		createLock(t, lock)
		scan(t, m)
		if cmd := m.Update(key); cmd != nil || m.mode != modeNormal {
			t.Errorf("%s: cmd = %v, mode = %d", key, cmd, m.mode)
		}
		if _, err := os.Stat(lock); err != nil {
			t.Errorf("%s: %v", key, err)
		}
	}
}

func TestLockChangedWhilePromptIsOpenIsKept(t *testing.T) {
	m, lock := newLockModel(t)
	createLock(t, lock)
	scan(t, m)
	now := time.Now()
	if err := os.Chtimes(lock, now, now); err != nil {
		t.Fatal(err)
	}
	m.HandleInternalMsg(m.Update(runeKey('y'))())
	if _, err := os.Stat(lock); err != nil {
		t.Fatalf("a lock taken after the scan was removed: %v", err)
	}
	if !strings.Contains(m.View(), "skipped index.lock (changed since the scan)") {
		t.Fatalf("result is not shown:\n%s", m.View())
	}
}

func TestStaleLockResultsAreIgnored(t *testing.T) {
	locks := []git.LockFile{{Name: "index.lock"}}
	m, _ := newLockModel(t)
	path := m.Repo.Path
	m.Update(runeKey('L'))
	m.Update(runeKey('L')) // supersedes the first scan
	for name, msg := range map[string]locksFoundMsg{
		"session": {locks: locks, session: 6, path: path, request: 2},
		"request": {locks: locks, session: 7, path: path, request: 1},
		"path":    {locks: locks, session: 7, path: "/other", request: 2},
	} {
		if handled, _ := m.HandleInternalMsg(msg); !handled || m.mode != modeNormal {
			t.Errorf("result from another %s: handled = %v, mode = %d", name, handled, m.mode)
		}
	}
	if _, cmd := m.HandleInternalMsg(locksRemovedMsg{session: 6, path: path}); cmd != nil || m.lastAction != "" {
		t.Error("removal result from another session was applied")
	}
	if m.HandleInternalMsg(locksFoundMsg{locks: locks, session: 7, path: path, request: 2}); m.mode != modeConfirm {
		t.Error("current result was ignored")
	}
}

func TestLockScanDoesNotInterruptOtherInput(t *testing.T) {
	for name, move := range map[string]func(*Model){
		"commit editor": func(m *Model) { m.mode = modeCommit },
		"other tab":     func(m *Model) { m.activeTab = TabBranches },
		"other prompt":  func(m *Model) { m.askConfirm(confirmation{verb: "Delete"}) },
	} {
		m, lock := newLockModel(t)
		createLock(t, lock)
		cmd := m.Update(runeKey('L'))
		move(m)
		before := m.mode
		m.HandleInternalMsg(cmd())
		if m.mode != before || m.confirm.verb == "Remove 1 lock" || !strings.Contains(m.statusText(), "press L") {
			t.Errorf("%s: mode = %d, status = %q", name, m.mode, m.statusText())
		}
	}
}

func TestLockPromptText(t *testing.T) {
	now := time.Now()
	lock := func(name string, age time.Duration, holder git.LockHolder) git.LockFile {
		return git.LockFile{Name: name, ModTime: now.Add(-age), Holder: holder}
	}
	for _, tc := range []struct {
		locks []git.LockFile
		want  string
	}{
		{[]git.LockFile{lock("index.lock", 90*time.Second, git.LockHolderNone)},
			`Remove 1 lock "index.lock", 1m old, no live holder?`},
		{[]git.LockFile{lock("index.lock", -time.Second, git.LockHolderUnknown)},
			`Remove 1 lock "index.lock", 0s old, cannot check holder?`},
		{[]git.LockFile{lock("index.lock", 3*time.Hour, git.LockHolderLive)},
			`Remove 1 lock "index.lock", 3h old, 1 in use (kept)?`},
		{[]git.LockFile{lock("a", 72*time.Hour, git.LockHolderNone), lock("b", 5*time.Second, git.LockHolderNone)},
			`Remove 2 locks, youngest 5s old, no live holder?`},
		{[]git.LockFile{lock("a", time.Hour, git.LockHolderLive), lock("b", 72*time.Hour, git.LockHolderUnknown)},
			`Remove 2 locks, youngest 1h old, 1 in use (kept), cannot check holder?`},
	} {
		for _, width := range []int{80, 120, 160} {
			m := newConfirmModel(TabStatus)
			m.SetSize(width, 40)
			m.askConfirm(lockConfirmation(tc.locks, now))
			line := strings.TrimSuffix(m.confirmLine(), "\n")
			// At 80 columns the longest variant may clip the hint, never the facts.
			if !strings.Contains(line, tc.want+" (y") || lipgloss.Width(line) > width {
				t.Errorf("width %d: prompt = %q, want %q", width, line, tc.want)
			}
		}
	}
}

func TestLockSummary(t *testing.T) {
	result := func(name string, err error) git.LockRemoval {
		return git.LockRemoval{Lock: git.LockFile{Name: name}, Err: err}
	}
	got, complete := lockSummary([]git.LockRemoval{
		result("a", nil), result("b", git.ErrLockHeld), result("c", nil), result("d", git.ErrLockGone), result("e", git.ErrLockHeld),
	})
	want := "removed 2 locks; skipped 2 locks (held by a live process); skipped d (already gone)"
	if got != want || complete {
		t.Errorf("summary = %q, %v, want %q", got, complete, want)
	}
}

func TestLockHint(t *testing.T) {
	const hint = "L checks lock files"
	for _, tc := range []struct {
		name string
		text string
		want bool
	}{
		{"lock", lockErrorText, true},
		{"unrelated", "fatal: bad revision: exit status 128", false},
	} {
		action := newConfirmModel(TabStatus)
		action.lastAction, action.lastErr = "commit", errors.New(tc.text)
		changes := newConfirmModel(TabStatus)
		changes.changesErr = errors.New(tc.text)
		for where, m := range map[string]*Model{"last action": &action, "changes": &changes} {
			view := m.View()
			if got := strings.Contains(view, hint); got != tc.want {
				t.Errorf("%s error next to %s: hint shown = %v", tc.name, where, got)
			}
			if h := lipgloss.Height(view); h > 40 {
				t.Errorf("%s error next to %s: frame is %d lines", tc.name, where, h)
			}
		}
	}
}
