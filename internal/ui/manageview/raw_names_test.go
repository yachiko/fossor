package manageview

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/yachiko/fossor/internal/git"
)

// Git must get the real name of a branch or file, and the terminal never.

// assertSanitised checks that the view shows name, and only its sanitised form.
func assertSanitised(t *testing.T, view, name string) {
	t.Helper()
	if !strings.Contains(view, git.Sanitize(name)) {
		t.Errorf("%q is not shown:\n%s", git.Sanitize(name), view)
	}
	if strings.Contains(view, name) || strings.Contains(view, "\u009b") || strings.Contains(view, "\x1b[2J") {
		t.Errorf("%q is shown raw:\n%q", name, view)
	}
}

func TestBranchActionsUseTheRealName(t *testing.T) {
	// Git forbids C0 controls and DEL in a ref name, but neither C1 controls
	// nor malformed UTF-8.
	for _, name := range []string{"c1\u009b2Jname", "malformed\xffname"} {
		t.Run(git.Sanitize(name), func(t *testing.T) {
			if runtime.GOOS != "linux" && !strings.Contains(name, "\u009b") {
				t.Skip("the file system may refuse the name")
			}
			m, run := actionRepo(t)
			branches := func() []string { return strings.Split(run("branch", "--format=%(refname:lstrip=2)"), "\n") }
			run("branch", name)

			selectBranch(t, m, name)
			assertSanitised(t, m.View(), name)
			assertSanitised(t, press(t, m, "s"), name)
			if got := run("branch", "--show-current"); got != name {
				t.Errorf("after switch: on %q", got)
			}
			selectBranch(t, m, name)
			m.Repo.Branch = name
			assertSanitised(t, m.View(), name)
			run("switch", "-q", "main")
			m.Repo.Branch = "main"

			selectBranch(t, m, name)
			m.Update(runeKey('r'))
			assertSanitised(t, m.View(), name)
			typeText(m, "renamed")
			m.HandleInternalMsg(runExec(t, m.Update(tea.KeyMsg{Type: tea.KeyEnter})))
			assertSanitised(t, m.View(), name)
			if got := branches(); !slices.Equal(got, []string{"main", "renamed"}) {
				t.Errorf("after rename: %q", got)
			}

			for _, keys := range []string{"d", "Dy"} {
				run("branch", name)
				selectBranch(t, m, name)
				if keys == "Dy" {
					m.Update(runeKey('D'))
					assertSanitised(t, m.confirmLine(), name)
					m.Update(tea.KeyMsg{Type: tea.KeyEsc})
				}
				assertSanitised(t, press(t, m, keys), name)
				if slices.Contains(branches(), name) {
					t.Errorf("%s did not delete the branch", keys)
				}
			}

			// The messages of the view itself.
			run("branch", name)
			selectBranch(t, m, name)
			m.Update(runeKey('D'))
			m.branches = nil
			m.Update(runeKey('y'))
			assertSanitised(t, m.View(), name)
		})
	}
}

func TestFileActionsUseTheRealPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("names are not valid there")
	}
	for _, name := range []string{"new\nline", "escape\x1b[2J", "c1\u009b2J", "tab\tquote\"\\"} {
		t.Run(git.Sanitize(name), func(t *testing.T) {
			m, run := actionRepo(t, name)
			status := func() string { return run("status", "--porcelain", "-z") }
			show := func() string {
				t.Helper()
				selectChange(t, m, name)
				change, _ := m.selectedChange()
				m.HandleInternalMsg(m.loadDiff(change)())
				view := m.View()
				if !strings.Contains(name, "\t") {
					assertSanitised(t, view, name)
				}
				return view
			}

			writeFile(t, m.Repo.Path, name, "edited\n")
			assertShown(t, show(), "+ edited")
			press(t, m, "i")
			if got := status(); got != "M  "+name+"\x00" {
				t.Errorf("after stage: %q", got)
			}
			assertShown(t, show(), "+ edited")
			press(t, m, "I")
			if got := status(); got != " M "+name+"\x00" {
				t.Errorf("after unstage: %q", got)
			}
			show()
			press(t, m, "xy")
			if got := status(); got != "" {
				t.Errorf("after discard: %q", got)
			}

			run("rm", "-q", "--cached", "--", ":(literal)"+name)
			run("commit", "-qm", "forget it")
			assertShown(t, show(), "+ base")
			press(t, m, "Xy")
			if _, err := os.Lstat(filepath.Join(m.Repo.Path, name)); !os.IsNotExist(err) {
				t.Errorf("after delete: %v", err)
			}
		})
	}
}
