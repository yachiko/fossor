package manageview

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/yachiko/fossor/internal/git"
)

var errLines = errors.New("hint: first \x1b[2Jhint\n\nfatal: the \u009breason\n\tindented: exit status 128")

// errLinesShown are the lines of errLines as they must appear, without indent.
var errLinesShown = []string{"hint: first ?[2Jhint", "fatal: the ?reason", "indented: exit status 128"}

// assertErrorLines checks that every line of errLines is on a row of its own.
func assertErrorLines(t *testing.T, view string) {
	t.Helper()
	rows := strings.Split(view, "\n")
	row := 0
	for _, want := range errLinesShown {
		for row < len(rows) && !strings.Contains(rows[row], want) {
			row++
		}
		if row == len(rows) {
			t.Fatalf("%q is not on a row of its own, in order:\n%s", want, view)
		}
		row++
	}
	for _, bad := range []string{"hint?", "reason?", "\x1b[2J", "\u009b"} {
		if strings.Contains(view, bad) {
			t.Errorf("view contains %q:\n%s", bad, view)
		}
	}
}

func TestListsAndDiffsShowErrorsLineByLine(t *testing.T) {
	change := []git.ChangeInfo{{Unstaged: 'M', DestinationPath: "f"}}
	for name, tc := range map[string]struct {
		tab int
		set func(*Model)
	}{
		"changes":    {TabStatus, func(m *Model) { m.changesErr = errLines }},
		"diff":       {TabStatus, func(m *Model) { m.changes, m.diffErr = change, errLines }},
		"history":    {TabHistory, func(m *Model) { m.commitsErr = errLines }},
		"stash list": {TabStash, func(m *Model) { m.stashErr = errLines }},
		"stash diff": {TabStash, func(m *Model) { m.stashDiffErr = errLines }},
		"branches":   {TabBranches, func(m *Model) { m.branchesErr = errLines }},
	} {
		t.Run(name, func(t *testing.T) {
			m := newConfirmModel(tc.tab)
			tc.set(&m)
			assertErrorLines(t, m.View())
		})
	}
}

// loadsWithoutPanel are the loads whose errors have no place in the layout.
var loadsWithoutPanel = map[string]func(error) tea.Msg{
	"refresh": func(err error) tea.Msg {
		return repoRefreshedMsg{repo: git.RepoInfo{Path: "/repo"}, err: err, path: "/repo"}
	},
	"remote":      func(err error) tea.Msg { return remoteLoadedMsg{err: err, path: "/repo"} },
	"staged diff": func(err error) tea.Msg { return stagedDiffLoadedMsg{err: err, path: "/repo"} },
	"lock files":  func(err error) tea.Msg { return locksFoundMsg{err: err, path: "/repo"} },
}

func TestLoadErrorsAreSummarisedOnTheStatusLine(t *testing.T) {
	for load, result := range loadsWithoutPanel {
		t.Run(load, func(t *testing.T) {
			m := newConfirmModel(TabStatus)
			m.showResult("stage all", "", nil)
			m.HandleInternalMsg(result(errLines))
			if got, want := m.statusText(), load+": fatal: the ?reason"; got != want {
				t.Errorf("status = %q, want %q", got, want)
			}
			assertErrorLines(t, m.View())

			m.HandleInternalMsg(result(nil))
			if m.lastAction != "" {
				t.Errorf("the error of %q outlives the next successful load", m.lastAction)
			}
			m.HandleInternalMsg(result(errLines))
			m.HandleInternalMsg(result(errors.New("fatal: other")))
			if m.lastAction != "" {
				t.Errorf("the error of %q outlives a later one", m.lastAction)
			}

			// The error of an action may still have to be acted on.
			m.showResult("stage all", "", errors.New("fatal: locked"))
			m.HandleInternalMsg(result(errLines))
			m.HandleInternalMsg(result(nil))
			assertShown(t, m.View(), "stage all: fatal: locked")

			// One line says everything on its own.
			m.showResult("stage all", "", nil)
			m.HandleInternalMsg(result(errors.New("fatal: no")))
			assertShown(t, m.View(), "stage all: done", load+": fatal: no")
		})
	}
}

func TestStatusLineIsOneRow(t *testing.T) {
	m := newConfirmModel(TabStatus)
	m.SetSize(minWidth, minHeight)
	m.SetStatus("pull other: fatal: first\nsecond")
	if got := m.statusText(); got != "pull other: fatal: first" {
		t.Errorf("status = %q", got)
	}
	m.HandleInternalMsg(remoteLoadedMsg{err: errors.New("fatal: " + strings.Repeat("目录 ", 60)), path: "/repo"})
	if text := m.statusText(); !strings.HasSuffix(text, "…") || lipgloss.Width(text) > minWidth-2 {
		t.Errorf("status = %q", text)
	}
}
