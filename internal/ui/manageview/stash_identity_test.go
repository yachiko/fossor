package manageview

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unsafe"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/yachiko/fossor/internal/git"
)

// runExec returns the message that ends an action. For an exec message, whose type
// is private, it does what Bubble Tea does: run the command, then its callback.
func runExec(t *testing.T, cmd tea.Cmd) tea.Msg {
	t.Helper()
	if cmd == nil {
		t.Fatal("no command to run")
	}
	msg := cmd()
	if finished, ok := msg.(execFinishedMsg); ok {
		return finished
	}
	process, ok := execField(msg, "cmd").(tea.ExecCommand)
	if !ok {
		t.Fatalf("command produced %T, want an exec message", msg)
	}
	return execField(msg, "fn").(tea.ExecCallback)(process.Run())
}

// execField returns a private field of msg, or nil when it has no such field.
func execField(msg any, name string) any {
	addressable := reflect.New(reflect.TypeOf(msg)).Elem()
	addressable.Set(reflect.ValueOf(msg))
	if addressable.Kind() != reflect.Struct || !addressable.FieldByName(name).IsValid() {
		return nil
	}
	f := addressable.FieldByName(name)
	return reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem().Interface()
}

// stashRepo is a real repository with the stashes "first" and "second", and
// "second" selected in a Stash tab that has loaded them.
func stashRepo(t *testing.T) (m *Model, run func(args ...string) string) {
	t.Helper()
	dir := t.TempDir()
	run = func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init")
	run("config", "user.email", "test@test.com")
	run("config", "user.name", "Test")
	run("config", "core.autocrlf", "false")
	writeTracked(t, dir, "base\n")
	run("add", "-A")
	run("commit", "-m", "base")
	for _, name := range []string{"second", "first"} { // "first" ends up on top
		writeTracked(t, dir, name+"\n")
		run("stash", "push", "-m", name)
	}

	model := New(git.NewExecGit(), git.RepoInfo{Path: dir, Branch: "main", DefaultBranch: "main"})
	m = &model
	m.SetSize(160, 40)
	m.activeTab = TabStash
	m.HandleInternalMsg(m.refreshStash()())
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	return m, run
}

func writeTracked(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func stashNames(list string) []string {
	var names []string
	for line := range strings.Lines(list) {
		names = append(names, line[strings.LastIndex(line, " ")+1:len(strings.TrimRight(line, "\n"))])
	}
	return names
}

// A stash pushed from another terminal shifts every stash@{n}. The drop must
// still remove the stash the prompt named.
func TestDropRemovesTheNamedStashAfterAnExternalPush(t *testing.T) {
	m, run := stashRepo(t)
	writeTracked(t, m.Repo.Path, "third\n")
	run("stash", "push", "-m", "third")

	m.Update(runeKey('d'))
	if view := m.View(); !strings.Contains(view, `second"?`) {
		t.Fatalf("prompt does not name the selected stash:\n%s", view)
	}
	m.HandleInternalMsg(runExec(t, m.Update(runeKey('y'))))

	if got, want := stashNames(run("stash", "list")), []string{"third", "first"}; !slices.Equal(got, want) {
		t.Fatalf("stashes left = %q, want %q", got, want)
	}
}

func TestPopAppliesTheSelectedStashAfterAnExternalPush(t *testing.T) {
	m, run := stashRepo(t)
	writeTracked(t, m.Repo.Path, "third\n")
	run("stash", "push", "-m", "third")

	m.HandleInternalMsg(runExec(t, m.Update(runeKey('p'))))

	if got, want := stashNames(run("stash", "list")), []string{"third", "first"}; !slices.Equal(got, want) {
		t.Errorf("stashes left = %q, want %q", got, want)
	}
	if got, err := os.ReadFile(filepath.Join(m.Repo.Path, "tracked.txt")); err != nil || string(got) != "second\n" {
		t.Errorf("tracked.txt = %q, %v; want the changes of the selected stash", got, err)
	}
}

// The reload after an earlier action has not landed when d and y are typed.
func TestDropDuringAReloadKeepsItsStash(t *testing.T) {
	m, run := stashRepo(t)
	run("stash", "drop", "stash@{0}")
	reload := m.refreshStash()
	m.Update(runeKey('d'))
	drop := m.Update(runeKey('y'))
	m.HandleInternalMsg(reload())
	m.HandleInternalMsg(runExec(t, drop))

	if got := run("stash", "list"); got != "" {
		t.Errorf("stashes left = %q, want none", got)
	}
}

func reloadsStashes(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	batch, _ := cmd().(tea.BatchMsg)
	return slices.ContainsFunc(batch, func(c tea.Cmd) bool {
		// The fake panics on the loaders it does not implement.
		defer func() { _ = recover() }()
		_, ok := c().(stashInfoMsg)
		return ok
	})
}

// stashListGit also answers the calls of the reload after an action.
type stashListGit struct {
	fakeStashGit
	diffOf *string
}

func (stashListGit) GetStashes(context.Context, string) ([]git.StashInfo, error) { return nil, nil }

func (g stashListGit) GetStashDiff(_ context.Context, _, commit string) (git.Diff, error) {
	*g.diffOf = commit
	return git.Diff{}, nil
}

func TestFailedStashOperationIsShownAndReloads(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{git.ErrStashChanged, "stash changed outside fossor: list reloaded"},
		{fmt.Errorf("stash applied but not dropped: %w", git.ErrStashChanged), "stash applied but not dropped: stash changed outside fossor: list reloaded"},
		{errors.New("disk full"), "disk full"},
	} {
		for _, keys := range []string{"p", "dy"} {
			m := newConfirmModel(TabStash)
			m.Git = stashListGit{fakeStashGit: fakeStashGit{err: tc.err}}
			var cmd tea.Cmd
			for _, key := range keys {
				cmd = m.Update(runeKey(key))
			}
			_, reload := m.HandleInternalMsg(runExec(t, cmd))
			if view := m.View(); !strings.Contains(view, tc.want) {
				t.Errorf("%s: %q is not shown:\n%s", keys, tc.want, view)
			}
			if !reloadsStashes(reload) {
				t.Errorf("%s: the stash list is not reloaded", keys)
			}
		}
	}
}

func TestStatusTabStashActionsReloadTheList(t *testing.T) {
	for _, action := range []string{"stash", "stash pop"} {
		m := newConfirmModel(TabStatus)
		m.Git = stashListGit{}
		_, reload := m.HandleInternalMsg(m.execFinished(action)(nil))
		if !reloadsStashes(reload) {
			t.Errorf("%s does not reload the stash list", action)
		}
	}
}

func TestStashDiffIsLoadedByCommit(t *testing.T) {
	var diffOf string
	m := newConfirmModel(TabStash)
	m.Git = stashListGit{diffOf: &diffOf}
	msg := m.loadStashDiff(m.stashCursor)()
	if diffOf != "c2" {
		t.Errorf("diff of %q was requested, want the selected stash c2", diffOf)
	}

	// Another stash takes over the position before the diff arrives.
	m.stashDiffLoaded = false
	m.stashEntries = []git.StashInfo{{Commit: "c3", Ref: "stash@{0}"}, {Commit: "c1", Ref: "stash@{1}"}}
	m.HandleInternalMsg(msg)
	if m.stashDiffLoaded {
		t.Error("the diff of another stash is shown for the selected one")
	}
}
