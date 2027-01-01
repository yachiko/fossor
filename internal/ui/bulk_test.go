package ui

import (
	"context"
	"fmt"
	"reflect"
	"sync"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/yachiko/fossor/internal/git"
	"github.com/yachiko/fossor/internal/ui/common"
)

// bulkGit is a fake whose remote operations and branch switches fail for the
// paths in fail. Other methods are not expected and panic on the nil interface.
type bulkGit struct {
	git.Git
	fail map[string]error
}

func (g *bulkGit) GetRepoInfo(_ context.Context, path string) (git.RepoInfo, error) {
	return git.RepoInfo{Path: path, Name: path[1:], Branch: "topic", DefaultBranch: "main"}, nil
}

func (g *bulkGit) Fetch(_ context.Context, path string) error { return g.fail[path] }

func (g *bulkGit) Pull(_ context.Context, path string) (string, error) { return "", g.fail[path] }

func (g *bulkGit) SwitchBranch(_ context.Context, path, _ string) (string, error) {
	return "", g.fail[path]
}

// newBulkApp returns an app on the main screen listing the named repos.
func newBulkApp(t *testing.T, g *bulkGit, names ...string) *App {
	t.Helper()
	instantStatusClear(t)
	a := NewApp(g, t.TempDir(), false, true, true, "")
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 20})
	for _, name := range names {
		repo, _ := g.GetRepoInfo(context.Background(), "/"+name)
		a.mainScreen.UpdateRepo(repo)
	}
	return a
}

// collect runs cmds, expanding batches and sequences, and returns the messages
// in order. Bubble Tea's sequence message is unexported, hence the reflection.
func collect(cmds ...tea.Cmd) []tea.Msg {
	var msgs []tea.Msg
	for _, cmd := range cmds {
		if cmd == nil {
			continue
		}
		msg := cmd()
		if v := reflect.ValueOf(msg); v.IsValid() && v.Type().ConvertibleTo(reflect.TypeFor[[]tea.Cmd]()) {
			msgs = append(msgs, collect(v.Convert(reflect.TypeFor[[]tea.Cmd]()).Interface().([]tea.Cmd)...)...)
			continue
		}
		msgs = append(msgs, msg)
	}
	return msgs
}

// startBulk presses a bulk key, delivers the opening status message and returns
// the undelivered ticks of the batch in completion order.
func startBulk(t *testing.T, a *App, key string) []common.BulkOperationTickMsg {
	t.Helper()
	_, cmd := a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)})
	var ticks []common.BulkOperationTickMsg
	for _, msg := range collect(cmd) {
		if tick, ok := msg.(common.BulkOperationTickMsg); ok {
			ticks = append(ticks, tick)
			continue
		}
		a.Update(msg)
	}
	if len(ticks) == 0 {
		t.Fatalf("key %q produced no bulk ticks", key)
	}
	return ticks
}

// Run with -race: Bubble Tea runs the refresh commands on their own goroutines
// while Update keeps replacing and re-sorting the repo list.
func TestBulkRefreshDoesNotRaceWithRepoUpdates(t *testing.T) {
	var names []string
	for i := range 20 {
		names = append(names, fmt.Sprintf("repo%02d", i))
	}
	a := newBulkApp(t, &bulkGit{}, names...)

	var wg sync.WaitGroup
	for i, tick := range startBulk(t, a, "F") {
		_, cmd := a.Update(tick)
		wg.Go(func() { collect(cmd) })
		// Renaming moves the row, so the list is re-ordered every time.
		name := names[i]
		for _, prefix := range []string{"z", "a", ""} {
			a.Update(common.RepoUpdatedMsg{Repo: git.RepoInfo{Path: "/" + name, Name: prefix + name}})
		}
	}
	wg.Wait()
}

func TestBulkTickForPrunedRepoSkipsRefresh(t *testing.T) {
	a := newBulkApp(t, &bulkGit{}, "alpha", "beta")
	ticks := startBulk(t, a, "F")
	a.mainScreen.Prune(map[string]bool{"/beta": true})
	for _, tick := range ticks {
		_, cmd := a.Update(tick)
		refreshed := false
		for _, msg := range collect(cmd) {
			if update, ok := msg.(common.RepoUpdatedMsg); ok {
				refreshed = true
				a.Update(update)
			}
		}
		if want := tick.Path == "/beta"; refreshed != want {
			t.Errorf("%s refreshed = %v, want %v", tick.Path, refreshed, want)
		}
	}
	if a.mainScreen.HasRepo("/alpha") {
		t.Error("pruned repo is back in the list")
	}
}
