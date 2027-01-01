package manageview

import (
	"context"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/yachiko/fossor/internal/git"
)

// fakeStashGit records local actions and stash operations instead of running
// them, and fails them with err. Any other call panics.
type fakeStashGit struct {
	git.Git
	err     error
	calls   *[][]string
	changes []git.ChangeInfo
}

// GetChanges is not recorded: it changes nothing.
func (g fakeStashGit) GetChanges(context.Context, string) ([]git.ChangeInfo, error) {
	return g.changes, nil
}

func (g fakeStashGit) record(call ...string) error {
	if g.calls != nil {
		*g.calls = append(*g.calls, call)
	}
	return g.err
}

func (g fakeStashGit) RunLocal(_ context.Context, path string, args ...string) (git.LocalOutput, error) {
	return git.LocalOutput{}, g.record(append([]string{"git", "-C", path}, args...)...)
}

func (g fakeStashGit) PopStash(_ context.Context, path, commit string) error {
	return g.record("PopStash", path, commit)
}

func (g fakeStashGit) DropStash(_ context.Context, path, commit string) error {
	return g.record("DropStash", path, commit)
}

// handedOver returns the process cmd would give the terminal to, or nil when it
// does something else. Bubble Tea keeps its exec message private, so read it by
// reflection; the process is not started.
func handedOver(msg tea.Msg) *exec.Cmd {
	v := reflect.ValueOf(msg)
	if v.Kind() != reflect.Struct || !v.FieldByName("cmd").IsValid() {
		return nil
	}
	process := reflect.ValueOf(execField(msg, "cmd"))
	return process.Elem().FieldByName("Cmd").Interface().(*exec.Cmd)
}

// execArgs runs cmd and returns the argv of the process it would give the
// terminal to, or the calls it made to the fakeStashGit of m.
func execArgs(t *testing.T, m *Model, cmd tea.Cmd) [][]string {
	t.Helper()
	if cmd == nil {
		return nil
	}
	msg := cmd()
	if process := handedOver(msg); process != nil {
		return [][]string{process.Args}
	}
	if _, ok := msg.(execFinishedMsg); !ok {
		t.Fatalf("command produced %T, want an exec message or a finished action", msg)
	}
	return *m.Git.(fakeStashGit).calls
}

func newConfirmModel(tab int) Model {
	m := New(fakeStashGit{calls: new([][]string)}, git.RepoInfo{Path: "/repo", Branch: "main", DefaultBranch: "main", Ahead: 1, Changes: 3})
	m.SetSize(120, 40)
	m.activeTab = tab
	m.commitsLoaded, m.branchesLoaded = true, true
	m.stashDiffLoaded, m.diffLoaded = true, true
	m.stashEntries = []git.StashInfo{{Commit: "c1", Ref: "stash@{0}", Message: "first"}, {Commit: "c2", Ref: "stash@{1}", Message: "second"}}
	m.branches = []git.BranchInfo{{Name: "main", IsCurrent: true}, {Name: "feature"}, {Name: "other"}}
	m.stashCursor, m.branchCursor = 1, 1
	return m
}

var (
	trackedChange   = git.ChangeInfo{Staged: ' ', Unstaged: 'M', DestinationPath: "dir/tracked.go"}
	renamedChange   = git.ChangeInfo{Staged: ' ', Unstaged: 'R', SourcePath: "old.go", DestinationPath: "new.go"}
	untrackedChange = git.ChangeInfo{Staged: '?', Unstaged: '?', DestinationPath: "scratch/"}
)

var confirmCases = []struct {
	name    string
	tab     int
	key     rune
	changes []git.ChangeInfo
	prompt  string
	want    [][]string
}{
	{"discard", TabStatus, 'x', []git.ChangeInfo{trackedChange}, `Discard changes to "dir/tracked.go"?`,
		[][]string{{"git", "-C", "/repo", "checkout", "-q", "--no-recurse-submodules", "HEAD", "--", ":(literal)dir/tracked.go"}}},
	{"discard rename", TabStatus, 'x', []git.ChangeInfo{renamedChange}, `Undo rename and delete new file "old.go" → "new.go"?`,
		[][]string{
			{"git", "-C", "/repo", "checkout", "-q", "--no-recurse-submodules", "HEAD", "--", ":(literal)old.go"},
			{"git", "-C", "/repo", "rm", "-q", "-f", "--", ":(literal)new.go"},
		}},
	{"delete untracked", TabStatus, 'X', []git.ChangeInfo{untrackedChange}, `Delete untracked "scratch/"?`,
		[][]string{{"git", "-C", "/repo", "clean", "-d", "-f", "--", ":(literal)scratch/"}}},
	{"stash drop", TabStash, 'd', nil, `Drop "stash@{1}: second"?`,
		[][]string{{"DropStash", "/repo", "c2"}}},
	{"force delete", TabBranches, 'D', nil, `Force-delete branch "feature"?`,
		[][]string{{"git", "-C", "/repo", "branch", "-D", "--", "feature"}}},
	{"reset hard", TabStatus, 'Z', nil, `Execute "reset --hard HEAD~1"?`,
		[][]string{{"git", "-C", "/repo", "reset", "--hard", "HEAD~1"}}},
}

// openConfirm presses the case's key and checks that it only opened a prompt.
func openConfirm(t *testing.T, tab int, key rune, changes []git.ChangeInfo) *Model {
	t.Helper()
	m := newConfirmModel(tab)
	m.changes = changes
	fake := m.Git.(fakeStashGit)
	fake.changes = changes
	m.Git = fake
	if cmd := m.Update(runeKey(key)); cmd != nil {
		t.Fatalf("%q returned a command before confirmation", key)
	}
	if m.mode != modeConfirm {
		t.Fatalf("%q did not open a confirmation", key)
	}
	return &m
}

func TestConfirmRunsTheTargetOnYes(t *testing.T) {
	for _, tc := range confirmCases {
		for _, yes := range []rune{'y', 'Y'} {
			t.Run(tc.name+"/"+string(yes), func(t *testing.T) {
				m := openConfirm(t, tc.tab, tc.key, tc.changes)
				got := execArgs(t, m, m.Update(runeKey(yes)))
				if !reflect.DeepEqual(got, tc.want) {
					t.Fatalf("commands = %q, want %q", got, tc.want)
				}
				if m.mode != modeNormal {
					t.Fatal("prompt stayed open")
				}
			})
		}
	}
}

func TestConfirmCancelsOnAnyOtherKey(t *testing.T) {
	keys := []tea.KeyMsg{
		runeKey('n'), runeKey('q'), runeKey('1'), runeKey('2'), runeKey('3'), runeKey('4'),
		runeKey('x'), runeKey('X'), runeKey('d'), runeKey('D'), runeKey('Z'),
		{Type: tea.KeyEsc}, {Type: tea.KeyTab}, {Type: tea.KeyShiftTab}, {Type: tea.KeyEnter}, {Type: tea.KeyCtrlR},
		{Type: tea.KeyRunes, Runes: []rune{'y'}, Paste: true},
	}
	for _, tc := range confirmCases {
		for _, key := range keys {
			t.Run(tc.name+"/"+key.String(), func(t *testing.T) {
				m := openConfirm(t, tc.tab, tc.key, tc.changes)
				if cmd := m.Update(key); cmd != nil {
					t.Fatalf("cancelling produced %T", cmd())
				}
				if m.mode != modeNormal || m.activeTab != tc.tab {
					t.Fatalf("mode = %d, tab = %d after cancelling", m.mode, m.activeTab)
				}
				if strings.Contains(m.View(), "y to confirm") {
					t.Fatal("prompt is still rendered")
				}
			})
		}
	}
}

func TestConfirmKeepsTargetWhenListReloads(t *testing.T) {
	for _, tc := range confirmCases {
		if tc.tab == TabStash {
			continue // the position in its prompt follows the stash, see below
		}
		t.Run(tc.name, func(t *testing.T) {
			m := openConfirm(t, tc.tab, tc.key, tc.changes)
			m.HandleInternalMsg(changesLoadedMsg{path: "/repo", changes: []git.ChangeInfo{
				{Staged: '?', Unstaged: 'M', DestinationPath: "another.go"}, untrackedChange,
			}})
			m.HandleInternalMsg(branchesLoadedMsg{path: "/repo", branches: []git.BranchInfo{{Name: "a"}, {Name: "b"}, {Name: "feature"}}})

			if view := m.View(); !strings.Contains(view, tc.prompt) {
				t.Fatalf("prompt changed after the reload:\n%s", view)
			}
			if got := execArgs(t, m, m.Update(runeKey('y'))); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("commands = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestStashReloadKeepsDropPromptOnItsStash(t *testing.T) {
	m := openConfirm(t, TabStash, 'd', nil)
	// A stash pushed elsewhere shifts every ref: stash@{1} is now "first".
	m.HandleInternalMsg(stashInfoMsg{path: "/repo", stashes: []git.StashInfo{
		{Commit: "c3", Ref: "stash@{0}", Message: "newest"},
		{Commit: "c1", Ref: "stash@{1}", Message: "first"},
		{Commit: "c2", Ref: "stash@{2}", Message: "second"},
	}})
	if view := m.View(); !strings.Contains(view, `Drop "stash@{2}: second"?`) || !strings.Contains(view, "> stash@{2}: second") {
		t.Fatalf("prompt or selection left the stash:\n%s", view)
	}
	want := [][]string{{"DropStash", "/repo", "c2"}}
	if got := execArgs(t, m, m.Update(runeKey('y'))); !reflect.DeepEqual(got, want) {
		t.Fatalf("commands = %q, want %q", got, want)
	}
}

func TestStashReloadCancelsDropPromptOfAGoneStash(t *testing.T) {
	m := openConfirm(t, TabStash, 'd', nil)
	m.HandleInternalMsg(stashInfoMsg{path: "/repo", request: 99})
	if m.mode != modeConfirm {
		t.Fatal("an ignored stale result cancelled the prompt")
	}

	// Another stash now has the same position and message.
	m.HandleInternalMsg(stashInfoMsg{path: "/repo", stashes: []git.StashInfo{
		{Commit: "c1", Ref: "stash@{0}", Message: "first"}, {Commit: "c4", Ref: "stash@{1}", Message: "second"},
	}})
	if m.mode != modeNormal {
		t.Fatal("reload left a prompt for a stash that is gone")
	}
	if cmd := m.Update(runeKey('y')); cmd != nil {
		t.Fatal("y ran a command after the prompt was cancelled")
	}
	if !strings.Contains(m.View(), "drop cancelled") {
		t.Fatal("the cancellation is not explained")
	}
}

func TestStashReloadKeepsOtherPrompts(t *testing.T) {
	m := openConfirm(t, TabBranches, 'D', nil)
	m.HandleInternalMsg(stashInfoMsg{path: "/repo"})
	if m.mode != modeConfirm {
		t.Fatal("stash reload cancelled a branch prompt")
	}
}

func TestConfirmPromptFitsTheFrame(t *testing.T) {
	for _, tc := range confirmCases {
		for _, height := range []int{24, 40} {
			t.Run(tc.name, func(t *testing.T) {
				m := newConfirmModel(tc.tab)
				m.changes = tc.changes
				// Fill the lists so that they compete with the prompt for space.
				for range 60 {
					m.changes = append(m.changes, trackedChange)
					m.stashEntries = append(m.stashEntries, git.StashInfo{Ref: "stash@{9}"})
					m.branches = append(m.branches, git.BranchInfo{Name: "filler"})
				}
				m.SetSize(120, height)
				before := lipgloss.Height(m.View())
				m.Update(runeKey(tc.key))

				view := m.View()
				if !strings.Contains(view, tc.prompt+confirmHint) {
					t.Fatalf("prompt %q is not rendered:\n%s", tc.prompt, view)
				}
				if got := lipgloss.Height(view); got > height || got != before {
					t.Fatalf("frame is %d lines, was %d, terminal has %d", got, before, height)
				}
			})
		}
	}
}

func TestConfirmLineIsSanitizedAndFits(t *testing.T) {
	for _, width := range []int{60, 80, 120} {
		for name, path := range map[string]string{
			"long":    strings.Repeat("nested/", 40) + "file.go",
			"wide":    strings.Repeat("目录/", 40) + "file.go",
			"control": "a\nb\x1b[31m\tc/" + strings.Repeat("z", 200) + "/file.go",
		} {
			m := newConfirmModel(TabStatus)
			m.SetSize(width, 40)
			m.changes = []git.ChangeInfo{{Staged: ' ', Unstaged: 'M', DestinationPath: path}}
			m.Update(runeKey('x'))

			line := strings.TrimSuffix(m.confirmLine(), "\n")
			if strings.ContainsAny(line, "\n\t") || strings.Contains(line, "\x1b[31m\tc") {
				t.Errorf("%s/%d: unsafe prompt %q", name, width, line)
			}
			if got := lipgloss.Width(line); got > width {
				t.Errorf("%s/%d: prompt is %d cells: %q", name, width, got, line)
			}
			// Below 80 columns only the one-line guarantee holds.
			if width >= 80 && (!strings.Contains(line, "file.go") || !strings.Contains(line, confirmHint)) {
				t.Errorf("%s/%d: prompt lost the file name or the hint: %q", name, width, line)
			}
		}
	}
}

func TestConfirmThenInputForDangerousInputAction(t *testing.T) {
	m := newConfirmModel(TabStatus)
	idx := m.keyMap["k"]
	m.actions = slices.Clone(m.actions)
	m.actions[idx].Dangerous = true

	m.Update(runeKey('k'))
	if m.mode != modeConfirm {
		t.Fatal("dangerous action did not ask for confirmation")
	}
	m.Update(runeKey('y'))
	if m.mode != modeInput || !m.textInput.Focused() {
		t.Fatal("confirming did not open the text input")
	}
	m.Update(runeKey('a'))
	got := execArgs(t, &m, m.Update(tea.KeyMsg{Type: tea.KeyEnter}))
	want := [][]string{{"git", "-C", "/repo", "cherry-pick", "--", "a"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("commands = %q, want %q", got, want)
	}
}

func TestNonDestructiveKeysRunImmediately(t *testing.T) {
	for _, tc := range []struct {
		tab int
		key rune
	}{
		{TabStatus, 's'}, {TabStatus, 'S'}, {TabStatus, 'a'}, {TabStatus, 'i'}, {TabStatus, 'I'}, {TabStatus, 'z'},
		{TabStash, 'p'}, {TabBranches, 'd'}, {TabBranches, 's'},
	} {
		m := newConfirmModel(tc.tab)
		m.changes = []git.ChangeInfo{trackedChange}
		if got := execArgs(t, &m, m.Update(runeKey(tc.key))); len(got) != 1 || m.mode != modeNormal {
			t.Errorf("tab %d key %q: commands = %q, mode = %d", tc.tab, tc.key, got, m.mode)
		}
	}
}

func TestConfirmIgnoresIneligibleTargets(t *testing.T) {
	for _, tc := range []struct {
		name   string
		tab    int
		key    rune
		change git.ChangeInfo
	}{
		{"discard untracked", TabStatus, 'x', untrackedChange},
		{"delete tracked", TabStatus, 'X', trackedChange},
		{"discard submodule", TabStatus, 'x', git.ChangeInfo{Unstaged: 'M', DestinationPath: "sub", IsSubmodule: true}},
		{"current branch", TabBranches, 'D', trackedChange},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newConfirmModel(tc.tab)
			m.changes = []git.ChangeInfo{tc.change}
			m.branchCursor = 0
			if cmd := m.Update(runeKey(tc.key)); cmd != nil || m.mode != modeNormal {
				t.Fatal("prompted for a target the key does not apply to")
			}
		})
	}
}
