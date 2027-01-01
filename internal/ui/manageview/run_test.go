package manageview

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/yachiko/fossor/internal/git"
	"github.com/yachiko/fossor/internal/ui/common"
)

func gitCall(args ...string) []string { return append([]string{"git", "-C", "/repo"}, args...) }

// registryRuns says how each registry action must run, by key. The commands
// without args are not built by the registry.
var registryRuns = map[string]struct {
	mode executionMode
	args []string
}{
	"p": {runsInTerminal, gitCall("pull")},
	"R": {runsInTerminal, gitCall("pull", "--rebase")},
	"u": {runsInTerminal, gitCall("push")},
	"f": {runsInTerminal, gitCall("fetch", "--prune")},
	"d": {runsCaptured, gitCall("switch", "--", "main")},
	"m": {runsInTerminalKeepingErrors, gitCall("merge", "--", "typed")},
	"b": {runsInTerminalKeepingErrors, gitCall("rebase", "--", "main")},
	"B": {runsInTerminal, gitCall("rebase", "-i", "--", "main")},
	"U": {runsInTerminal, gitCall("submodule", "update", "--init", "--recursive")},
	"s": {runsCaptured, gitCall("stash")},
	"S": {runsCaptured, gitCall("stash", "pop")},
	"a": {runsCaptured, gitCall("add", "-A")},
	"i": {runsCaptured, gitCall("add", "--", ":(literal)old.go", ":(literal)new.go")},
	"I": {runsCaptured, gitCall("reset", "HEAD", "--", ":(literal)old.go", ":(literal)new.go")},
	"c": {runsInTerminal, nil},
	"C": {runsInTerminal, gitCall("commit")},
	"z": {runsCaptured, gitCall("reset", "--soft", "HEAD~1")},
	"Z": {runsCaptured, gitCall("reset", "--hard", "HEAD~1")},
	"L": {runsInternally, nil},
	"k": {runsInTerminalKeepingErrors, gitCall("cherry-pick", "--", "typed")},
}

// assertRuns runs cmd and checks that it reached Git in the given way only.
func assertRuns(t *testing.T, m *Model, cmd tea.Cmd, mode executionMode, want ...[]string) {
	t.Helper()
	if cmd == nil {
		t.Fatal("no command")
	}
	process := handedOver(cmd())
	calls := *m.Git.(fakeStashGit).calls
	if mode == runsCaptured {
		if process != nil || !reflect.DeepEqual(calls, want) {
			t.Errorf("terminal = %v, captured = %q; want captured %q", process, calls, want)
		}
		return
	}
	if process == nil || len(calls) != 0 || !reflect.DeepEqual([][]string{process.Args}, want) {
		t.Fatalf("terminal = %v, captured = %q; want the terminal for %q", process, calls, want)
	}
	if copied := process.Stderr != nil; copied != (mode == runsInTerminalKeepingErrors) {
		t.Errorf("stderr copied = %v", copied)
	}
}

func TestRegistryActionsRunAsClassified(t *testing.T) {
	for _, action := range AllActions() {
		t.Run(action.Name, func(t *testing.T) {
			want, ok := registryRuns[action.Key]
			if !ok || action.Run.mode == unclassified || action.Run.why == "" {
				t.Fatalf("not classified with a reason: %+v, listed here = %v", action.Run, ok)
			}
			if action.Run.mode != want.mode {
				t.Fatalf("mode = %d, want %d", action.Run.mode, want.mode)
			}
			if want.args == nil {
				return
			}
			m := newConfirmModel(TabStatus)
			if action.UsesSelected {
				assertRuns(t, &m, m.executeSelectedAction(action, renamedChange), want.mode, want.args)
			} else {
				assertRuns(t, &m, m.executeAction(action, "typed"), want.mode, want.args)
			}
		})
	}
}

func TestOtherActionsRunAsClassified(t *testing.T) {
	enter := tea.KeyMsg{Type: tea.KeyEnter}
	for _, tc := range []struct {
		name string
		tab  int
		keys []tea.KeyMsg
		mode executionMode
		want []string
	}{
		{"switch", TabBranches, []tea.KeyMsg{runeKey('s')}, runsCaptured, gitCall("switch", "--", "feature")},
		{"switch with enter", TabBranches, []tea.KeyMsg{enter}, runsCaptured, gitCall("switch", "--", "feature")},
		{"create", TabBranches, []tea.KeyMsg{runeKey('n'), runeKey('x'), enter}, runsCaptured, gitCall("branch", "--", "x")},
		{"rename", TabBranches, []tea.KeyMsg{runeKey('r'), runeKey('x'), enter}, runsCaptured, gitCall("branch", "-m", "--", "feature", "x")},
		{"delete", TabBranches, []tea.KeyMsg{runeKey('d')}, runsCaptured, gitCall("branch", "-d", "--", "feature")},
		{"stash pop", TabStash, []tea.KeyMsg{runeKey('p')}, runsCaptured, []string{"PopStash", "/repo", "c2"}},
		{"inline commit", TabStatus, []tea.KeyMsg{runeKey('c'), runeKey('x'), {Type: tea.KeyCtrlD}}, runsInTerminal, gitCall("commit", "-m", "x")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newConfirmModel(tc.tab)
			var cmd tea.Cmd
			for _, key := range tc.keys {
				cmd = m.Update(key)
			}
			assertRuns(t, &m, cmd, tc.mode, tc.want)
		})
	}
	// The ones that ask first; their arguments are in confirmCases.
	for _, tc := range confirmCases {
		t.Run(tc.name, func(t *testing.T) {
			m := openConfirm(t, tc.tab, tc.key, tc.changes)
			assertRuns(t, m, m.Update(runeKey('y')), runsCaptured, tc.want...)
		})
	}
}

// reloadGit also answers the loaders.
type reloadGit struct{ fakeStashGit }

func (reloadGit) GetRepoInfo(_ context.Context, path string) (git.RepoInfo, error) {
	return git.RepoInfo{Path: path, Branch: "reloaded"}, nil
}
func (reloadGit) GetStashes(context.Context, string) ([]git.StashInfo, error)  { return nil, nil }
func (reloadGit) GetChanges(context.Context, string) ([]git.ChangeInfo, error) { return nil, nil }
func (reloadGit) GetLog(context.Context, string, int) ([]git.CommitInfo, error) {
	return nil, nil
}
func (reloadGit) GetBranches(context.Context, string, string) ([]git.BranchInfo, error) {
	return []git.BranchInfo{{Name: "reloaded"}}, nil
}

// loads runs a batch and counts its messages by type.
func loads(cmd tea.Cmd) map[string]int {
	got := make(map[string]int)
	if cmd == nil {
		return got
	}
	batch, _ := cmd().(tea.BatchMsg)
	for _, c := range batch {
		got[reflect.TypeOf(c()).Name()]++
	}
	return got
}

func TestOneActionAtATime(t *testing.T) {
	m := newConfirmModel(TabStatus)
	m.Git = reloadGit{}
	m.changes = []git.ChangeInfo{trackedChange, untrackedChange}
	stage := m.Update(runeKey('a'))
	if view := m.View(); !strings.Contains(view, "running stage all…") {
		t.Fatalf("no running indication:\n%s", view)
	}

	for tab, keys := range map[int]string{
		TabStatus:   "pRufdmbBUsSaiIcCzZLkxX",
		TabStash:    "pd",
		TabBranches: "snrdD",
	} {
		m.switchTab(tab)
		for _, key := range keys {
			if cmd := m.Update(runeKey(key)); cmd != nil || m.mode != modeNormal || m.branchInputMode {
				t.Errorf("tab %d: %q did something while an action was running", tab, key)
			}
		}
		if cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter}); cmd != nil {
			t.Errorf("tab %d: enter did something while an action was running", tab)
		}
		if view := m.View(); !strings.Contains(view, "running stage all…") {
			t.Errorf("tab %d: no running indication", tab)
		}
	}

	m.switchTab(TabBranches)
	m.branchCursor = 0
	if m.Update(tea.KeyMsg{Type: tea.KeyDown}); m.branchCursor != 1 {
		t.Error("down did not move the selection")
	}
	m.switchTab(TabStatus)
	if m.Update(tea.KeyMsg{Type: tea.KeyTab}); m.activeTab != TabHistory {
		t.Error("tab did not switch")
	}
	assertSwitchToMain(t, m.Update(tea.KeyMsg{Type: tea.KeyEsc}))

	m.switchTab(TabStatus)
	_, reload := m.HandleInternalMsg(stage())
	if got, want := loads(reload), map[string]int{"repoRefreshedMsg": 1, "stashInfoMsg": 1, "changesLoadedMsg": 1}; !reflect.DeepEqual(got, want) {
		t.Errorf("reload = %v, want %v", got, want)
	}
	if view := m.View(); strings.Contains(view, "running") || !strings.Contains(view, "stage all: done") {
		t.Errorf("the result is not shown:\n%s", view)
	}
	if m.Update(runeKey('a')) == nil {
		t.Error("the next action does not start")
	}
}

// A pull may wait for a background fetch. The terminal must not be taken while
// an action started in the meantime is still running.
func TestWaitingRemoteActionBlocksOthers(t *testing.T) {
	m := newConfirmModel(TabStatus)
	m.Coordinator = git.NewOperationCoordinator()
	pull := m.Update(runeKey('p'))
	if m.Update(runeKey('a')) != nil || m.Update(runeKey('p')) != nil {
		t.Fatal("an action started while pull was waiting")
	}
	_, handOver := m.HandleInternalMsg(pull())
	if process := handedOver(handOver()); process == nil || !slices.Equal(process.Args, gitCall("pull")) {
		t.Fatalf("process = %v", process)
	}
}

func TestLocksFoundDuringAnActionOpenNoPrompt(t *testing.T) {
	m := newConfirmModel(TabStatus)
	m.Update(runeKey('L'))
	m.Update(runeKey('a'))
	m.HandleInternalMsg(locksFoundMsg{locks: []git.LockFile{{Name: "index.lock"}}, path: "/repo", request: 1})
	if m.mode != modeNormal {
		t.Error("offered to remove a lock that may belong to the running action")
	}
}

func TestLoadsFromBeforeTheEndOfAnActionAreDropped(t *testing.T) {
	m := newConfirmModel(TabBranches)
	m.Git = reloadGit{}
	action := m.Update(runeKey('d'))
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlR})
	stale := branchesLoadedMsg{path: "/repo", request: m.branchesRequest, branches: []git.BranchInfo{{Name: "stale"}}}
	m.HandleInternalMsg(action())
	m.HandleInternalMsg(stale)
	if m.branchesLoaded {
		t.Error("branches read while the action was running are shown as current")
	}
}

func TestClosingTheViewKeepsTheActionRunning(t *testing.T) {
	view, closeView := context.WithCancel(context.Background())
	app, quit := context.WithCancel(context.Background())
	defer quit()
	m := newConfirmModel(TabStatus)
	m.Git = reloadGit{fakeStashGit{err: errors.New("fatal: late\nmore")}}
	m.SetContext(view, 1)
	m.SetActionContext(app)
	var seen context.Context
	cmd := m.capture("switch x", func(ctx context.Context) (string, error) {
		seen = ctx
		closeView()
		if ctx.Err() != nil {
			t.Error("closing the view stopped the action")
		}
		return "", errors.New("fatal: late\nmore")
	})
	var finished execFinishedMsg
	var updated common.RepoUpdatedMsg
	var result common.OperationResultMsg
	for _, c := range cmd().(tea.BatchMsg) {
		switch msg := c().(type) {
		case execFinishedMsg:
			finished = msg
		case common.RepoUpdatedMsg:
			updated = msg
		case common.OperationResultMsg:
			result = msg
		}
	}
	if updated.Repo.Branch != "reloaded" {
		t.Error("the main screen is not told the new state")
	}
	if result.Err == nil || result.Err.Error() != "fatal: late" {
		t.Errorf("the main screen is not told of the failure: %v", result.Err)
	}
	if quit(); seen.Err() == nil {
		t.Error("quitting does not stop the action")
	}

	reopened := newConfirmModel(TabStatus)
	reopened.Git = reloadGit{}
	reopened.SetContext(context.Background(), 2)
	if _, reload := reopened.HandleInternalMsg(finished); loads(reload)["changesLoadedMsg"] != 1 || reopened.lastAction != "" {
		t.Error("a view reopened on the repository does not reload exactly once")
	}
	other := newConfirmModel(TabStatus)
	other.SetContext(context.Background(), 3)
	other.Repo.Path = "/other"
	if handled, reload := other.HandleInternalMsg(finished); !handled || reload != nil {
		t.Error("the view of another repository reacted")
	}
}

// failingGit fails the command with the given number, counting from 1.
type failingGit struct {
	git.Git
	failAt int
	calls  *int
}

func (g failingGit) RunLocal(context.Context, string, ...string) (git.LocalOutput, error) {
	*g.calls++
	if *g.calls == g.failAt {
		return git.LocalOutput{}, errors.New("fatal: no")
	}
	return git.LocalOutput{}, nil
}

func TestSeveralStepsStopAtTheFirstFailure(t *testing.T) {
	for failAt, want := range []string{
		1: "restore new.go: step 1 of 2, git checkout: fatal: no",
		2: "restore new.go: step 2 of 2, git clean: fatal: no",
	} {
		if failAt == 0 {
			continue
		}
		calls := 0
		m := openConfirm(t, TabStatus, 'x', []git.ChangeInfo{renamedChange})
		m.Git = failingGit{failAt: failAt, calls: &calls}
		m.HandleInternalMsg(m.Update(runeKey('y'))())
		if calls != failAt {
			t.Errorf("%d commands ran, want %d", calls, failAt)
		}
		if view := m.View(); !strings.Contains(view, want) {
			t.Errorf("%q is not shown:\n%s", want, view)
		}
	}
}

func TestGitMessagesDropsWhatGitDidNotWrite(t *testing.T) {
	const stream = "Rebasing (1/2)\rpassword? hunter2\nerror: could not apply\nerr\nhint: resolve\n> typed\nfatal: last"
	for _, size := range []int{1, 7, len(stream)} {
		var w gitMessages
		for chunk := range slices.Chunk([]byte(stream), size) {
			if n, err := w.Write(chunk); n != len(chunk) || err != nil {
				t.Fatal(n, err)
			}
		}
		if got := w.String(); got != "error: could not apply\nhint: resolve\nfatal: last" {
			t.Errorf("chunks of %d: kept %q", size, got)
		}
	}
}

// actionRepo is a repository with one commit, shown in a view of real Git.
func actionRepo(t *testing.T, files ...string) (m *Model, run func(args ...string) string) {
	t.Helper()
	dir := t.TempDir()
	run = func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimRight(string(out), "\n")
	}
	run("init", "-b", "main")
	run("config", "user.email", "test@test.com")
	run("config", "user.name", "Test")
	run("config", "core.autocrlf", "false")
	for _, name := range append([]string{"tracked.txt"}, files...) {
		writeFile(t, dir, name, "base\n")
	}
	run("add", "-A")
	run("commit", "-m", "base")
	model := New(git.NewExecGit(), git.RepoInfo{Path: dir, Branch: "main", DefaultBranch: "main", Changes: 1})
	m = &model
	m.SetSize(160, 40)
	return m, run
}

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// press types keys, runs the action the last one starts, and returns the view.
func press(t *testing.T, m *Model, keys string) string {
	t.Helper()
	var cmd tea.Cmd
	for _, key := range keys {
		cmd = m.Update(runeKey(key))
	}
	m.HandleInternalMsg(runExec(t, cmd))
	return m.View()
}

func selectChange(t *testing.T, m *Model, path string) {
	t.Helper()
	m.HandleInternalMsg(m.loadChanges()())
	m.fileCursor = slices.IndexFunc(m.changes, func(c git.ChangeInfo) bool { return c.DestinationPath == path })
	if m.fileCursor < 0 {
		t.Fatalf("%q is not in %+v", path, m.changes)
	}
}

func selectBranch(t *testing.T, m *Model, name string) {
	t.Helper()
	m.activeTab = TabBranches
	m.HandleInternalMsg(m.loadBranches()())
	m.branchCursor = slices.IndexFunc(m.branches, func(b git.BranchInfo) bool { return b.Name == name })
	if m.branchCursor < 0 {
		t.Fatalf("%q is not in %+v", name, m.branches)
	}
}

func assertShown(t *testing.T, view string, want ...string) {
	t.Helper()
	for _, text := range want {
		if !strings.Contains(view, text) {
			t.Errorf("%q is not shown:\n%s", text, view)
		}
	}
}

func TestFailedBranchActionsShowGitsReason(t *testing.T) {
	m, run := actionRepo(t)
	run("switch", "-c", "side")
	writeTracked(t, m.Repo.Path, "side\n")
	run("commit", "-am", "side")
	run("switch", "main")

	selectBranch(t, m, "side")
	assertShown(t, press(t, m, "d"), "delete side: error: the branch 'side' is not fully merged")
	writeTracked(t, m.Repo.Path, "local\n")
	selectBranch(t, m, "side")
	assertShown(t, press(t, m, "s"), "switch side: error: Your local changes to the following files would be overwritten by checkout:",
		"\n      tracked.txt", "Please commit your changes or stash them")

	run("checkout", "tracked.txt")
	selectBranch(t, m, "side")
	assertShown(t, press(t, m, "s"), "switch side: Switched to branch 'side'")
}

func TestLockedIndexShowsTheLockHint(t *testing.T) {
	m, _ := actionRepo(t)
	writeTracked(t, m.Repo.Path, "changed\n")
	createLock(t, filepath.Join(m.Repo.Path, ".git", "index.lock"))
	for _, keys := range []string{"a", "i"} {
		selectChange(t, m, "tracked.txt")
		assertShown(t, press(t, m, keys), ": fatal: Unable to create", "index.lock': File exists", "L checks lock files")
	}
	selectBranch(t, m, "main")
	m.showResult("switch x", "", m.lastErr)
	assertShown(t, m.View(), "L on the Status tab checks lock files")
}

func TestFileActionsWithUnusualNames(t *testing.T) {
	names := []string{"with space.txt", "glob[ab].txt", "-n"}
	m, run := actionRepo(t, append(names, "globa.txt")...)
	status := func() string { return run("-c", "core.quotePath=false", "status", "--porcelain", "-z") }
	writeFile(t, m.Repo.Path, "globa.txt", "other\n") // what the pattern would match
	other := status()
	for _, name := range names {
		writeFile(t, m.Repo.Path, name, "changed\n")
		selectChange(t, m, name)
		press(t, m, "i")
		if got := status(); !strings.Contains(got, "M  "+name+"\x00") || !strings.Contains(got, " M globa.txt\x00") {
			t.Errorf("%q after stage: %q", name, got)
		}
		selectChange(t, m, name)
		press(t, m, "I")
		if got := status(); !strings.Contains(got, " M "+name+"\x00") {
			t.Errorf("%q after unstage: %q", name, got)
		}
		selectChange(t, m, name)
		press(t, m, "xy")
		if got := status(); got != other {
			t.Errorf("%q after discard: %q", name, got)
		}
	}
	untracked := "-new [x] file"
	writeFile(t, m.Repo.Path, untracked, "x")
	selectChange(t, m, untracked)
	assertShown(t, press(t, m, "Xy"), "delete "+untracked+": Removing "+untracked)
	if got := status(); got != other {
		t.Errorf("after delete: %q", got)
	}
}

// Git cannot check the source of a staged rename out of the index, which no
// longer has it. That used to look like success. Unstaging the rename first
// restores both paths.
func TestDiscardStagedRename(t *testing.T) {
	m, run := actionRepo(t)
	run("mv", "tracked.txt", "moved.txt")
	before := run("status", "--porcelain")
	selectChange(t, m, "moved.txt")
	assertShown(t, press(t, m, "xy"), "step 1 of 2, git checkout: error: pathspec ':(literal)tracked.txt' did not match")
	if got := run("status", "--porcelain"); got != before {
		t.Errorf("the failed discard changed something: %q", got)
	}

	press(t, m, "I")
	selectChange(t, m, "moved.txt")
	press(t, m, "Xy")
	selectChange(t, m, "tracked.txt")
	press(t, m, "xy")
	if got := run("status", "--porcelain"); got != "" {
		t.Errorf("not restored: %q", got)
	}
}

// The terminal is the test's own stderr here; what matters is that the reason is
// still known afterwards.
func TestTerminalActionsKeepGitsReason(t *testing.T) {
	m, run := actionRepo(t)
	run("switch", "-c", "side")
	m.Repo.Branch = "side"
	writeTracked(t, m.Repo.Path, "dirty\n")
	assertShown(t, press(t, m, "b"), "rebase: error: cannot rebase: You have unstaged changes.\n", "\n    error: ")

	m.Update(runeKey('m'))
	for _, key := range "nope" {
		m.Update(runeKey(key))
	}
	m.HandleInternalMsg(runExec(t, m.Update(tea.KeyMsg{Type: tea.KeyEnter})))
	assertShown(t, m.View(), "merge: merge: nope - not something we can merge")
}
