package manageview

import (
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/yachiko/fossor/internal/git"
)

var (
	checkoutHead = []string{"checkout", "-q", "--no-recurse-submodules", "HEAD", "--"}
	removeNew    = []string{"rm", "-q", "-f", "--"}
)

// pathCall is the call of a command in /repo with literal pathspecs.
func pathCall(command []string, paths ...string) []string {
	call := gitCall(command...)
	for _, path := range paths {
		call = append(call, ":(literal)"+path)
	}
	return call
}

var discardCases = []struct {
	status string
	source string
	prompt string // up to the path, which is a.go
	want   [][]string
}{
	{" M", "", `Discard changes to`, [][]string{pathCall(checkoutHead, "a.go")}},
	{"M ", "", `Discard staged changes to`, [][]string{pathCall(checkoutHead, "a.go")}},
	{"MM", "", `Discard staged and unstaged changes to`, [][]string{pathCall(checkoutHead, "a.go")}},
	{"MD", "", `Discard staged and unstaged changes to`, [][]string{pathCall(checkoutHead, "a.go")}},
	{"DA", "", `Discard staged and unstaged changes to`, [][]string{pathCall(checkoutHead, "a.go")}},
	{"D ", "", `Discard staged deletion of`, [][]string{pathCall(checkoutHead, "a.go")}},
	{" D", "", `Discard deletion of`, [][]string{pathCall(checkoutHead, "a.go")}},
	{"T ", "", `Discard staged changes to`, [][]string{pathCall(checkoutHead, "a.go")}},
	{" T", "", `Discard changes to`, [][]string{pathCall(checkoutHead, "a.go")}},
	{"A ", "", `Delete new file`, [][]string{pathCall(removeNew, "a.go")}},
	{"AM", "", `Delete new file`, [][]string{pathCall(removeNew, "a.go")}},
	{" A", "", `Delete new file`, [][]string{pathCall(removeNew, "a.go")}},
	{"C ", "old.go", `Delete new file`, [][]string{pathCall(removeNew, "a.go")}},
	{" C", "old.go", `Delete new file`, [][]string{pathCall(removeNew, "a.go")}},
	{"R ", "old.go", `Undo rename and delete new file`, [][]string{pathCall(checkoutHead, "old.go"), pathCall(removeNew, "a.go")}},
	{"RM", "old.go", `Undo rename and delete new file`, [][]string{pathCall(checkoutHead, "old.go"), pathCall(removeNew, "a.go")}},
	{" R", "old.go", `Undo rename and delete new file`, [][]string{pathCall(checkoutHead, "old.go"), pathCall(removeNew, "a.go")}},
	// HEAD has the new path as well: its deletion is staged.
	{"DR", "old.go", `Undo rename and delete new file`, [][]string{pathCall(checkoutHead, "old.go", "a.go")}},
}

func TestDiscardCommandsAndPrompts(t *testing.T) {
	for _, tc := range discardCases {
		t.Run(tc.status, func(t *testing.T) {
			change := git.ChangeInfo{Staged: tc.status[0], Unstaged: tc.status[1], SourcePath: tc.source, DestinationPath: "a.go"}
			m := openConfirm(t, TabStatus, 'x', []git.ChangeInfo{change})
			target := ` "a.go"?`
			if strings.HasPrefix(tc.prompt, "Undo") {
				target = ` "old.go" → "a.go"?`
			}
			if line := m.confirmLine(); !strings.Contains(line, "  "+tc.prompt+target+confirmHint) {
				t.Errorf("prompt = %q", line)
			}
			if got := execArgs(t, m, m.Update(runeKey('y'))); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("commands = %q, want %q", got, tc.want)
			}

			change.DestinationPath = strings.Repeat("目录/", 40) + "file.go"
			for _, width := range []int{40, 60, 80, 120} {
				m := openConfirm(t, TabStatus, 'x', []git.ChangeInfo{change})
				m.SetSize(width, 40)
				line := strings.TrimSuffix(m.confirmLine(), "\n")
				if strings.Contains(line, "\n") || lipgloss.Width(line) > width || !strings.Contains(line, tc.prompt) {
					t.Errorf("%d columns: %q", width, line)
				}
			}

			for _, key := range []tea.KeyMsg{runeKey('n'), {Type: tea.KeyEsc}} {
				m := openConfirm(t, TabStatus, 'x', []git.ChangeInfo{change})
				if cmd := m.Update(key); cmd != nil || m.mode != modeNormal || len(*m.Git.(fakeStashGit).calls) != 0 {
					t.Errorf("%s did not just cancel", key)
				}
			}
		})
	}
}

func TestDiscardRefusalForEveryConflictState(t *testing.T) {
	if width := lipgloss.Width(conflictRefusal); width > 78 {
		t.Errorf("the message takes %d cells and wraps on 80 columns", width)
	}
	for _, status := range []string{"DD", "AU", "UD", "UA", "DU", "AA", "UU"} {
		m := newConfirmModel(TabStatus)
		m.SetSize(80, 24)
		m.changes = []git.ChangeInfo{{Staged: status[0], Unstaged: status[1], DestinationPath: "a.go"}}
		if cmd := m.Update(runeKey('x')); cmd != nil || m.mode != modeNormal {
			t.Errorf("%s: offered for discarding", status)
		}
		if view := m.View(); !strings.Contains(view, conflictRefusal) {
			t.Errorf("%s: no reason given:\n%s", status, view)
		}
		m.changes = []git.ChangeInfo{trackedChange}
		m.Update(runeKey('x'))
		if m.statusMsg != "" {
			t.Errorf("%s: the reason outlives the next discard", status)
		}
	}
}

func TestPathsOverlap(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"a", "a", true}, {"a", "a/b", true}, {"a/b", "a", true}, {"a", "a/", true},
		{"a", "ab", false}, {"a/b", "a/c", false},
	} {
		if got := pathsOverlap(tc.a, tc.b); got != tc.want {
			t.Errorf("pathsOverlap(%q, %q) = %v", tc.a, tc.b, got)
		}
	}
}
