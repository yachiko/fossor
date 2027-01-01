package ui

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/yachiko/fossor/internal/git"
	"github.com/yachiko/fossor/internal/ui/common"
	"github.com/yachiko/fossor/internal/ui/mainscreen"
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

func tick(batch uint64, total int, op, name string, err error) common.BulkOperationTickMsg {
	return common.BulkOperationTickMsg{Batch: batch, Total: total, RepoName: name, Path: "/" + name, Op: op, Err: err}
}

// assertExactStatus checks the whole message, unlike assertStatus.
func assertExactStatus(t *testing.T, a *App, want string) {
	t.Helper()
	if got := strings.TrimSpace(ansi.Strip(statusLine(t, a))); got != want {
		t.Errorf("status line = %q, want %q", got, want)
	}
}

func TestBulkCompletionIsShownLastInAnyDeliveryOrder(t *testing.T) {
	g := &bulkGit{fail: map[string]error{"/beta": errors.New("offline")}}
	a := newBulkApp(t, g, "alpha", "beta", "gamma")
	ticks := startBulk(t, a, "P")
	assertExactStatus(t, a, "Pulling visible repos...")
	if len(ticks) != 3 {
		t.Fatalf("got %d ticks, want 3", len(ticks))
	}
	slices.Reverse(ticks) // the repo that finished last is delivered first

	for i, want := range []string{"pull gamma done", "pull beta (error)"} {
		if _, ok := send(a, ticks[i]); ok {
			t.Errorf("tick %d scheduled an auto-clear", i)
		}
		assertExactStatus(t, a, want)
	}
	clearSummary := mustSchedule(t, a, ticks[2])
	assertExactStatus(t, a, "Bulk pull complete: 2 ok, 1 failed (beta)")
	if len(a.bulkBatches) != 0 {
		t.Errorf("finished batch still tracked: %v", a.bulkBatches)
	}
	a.Update(clearSummary)
	assertExactStatus(t, a, "")
}

func TestBulkSummaryCounts(t *testing.T) {
	failure := errors.New("offline")
	for _, tc := range []struct {
		name   string
		ok     []string
		failed []string
		want   string
	}{
		{"all ok", []string{"a", "b"}, nil, "Bulk fetch complete: 2 ok"},
		{"mixed", []string{"a", "b"}, []string{"d", "c"}, "Bulk fetch complete: 2 ok, 2 failed (c, d)"},
		{"all failed", nil, []string{"a", "b", "c"}, "Bulk fetch complete: 0 ok, 3 failed (a, b, c)"},
		{"many failed", []string{"a"}, []string{"b", "c", "d", "e", "f"}, "Bulk fetch complete: 1 ok, 5 failed (b, c, d, +2 more)"},
		{"single ok", []string{"a"}, nil, "Bulk fetch complete: 1 ok"},
		{"single failed", nil, []string{"a"}, "Bulk fetch complete: 0 ok, 1 failed (a)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newBulkApp(t, &bulkGit{})
			total := len(tc.ok) + len(tc.failed)
			for _, name := range tc.failed {
				a.Update(tick(1, total, "fetch", name, failure))
			}
			for _, name := range tc.ok {
				a.Update(tick(1, total, "fetch", name, nil))
			}
			assertExactStatus(t, a, tc.want)
		})
	}
}

func TestInterleavedBulkBatchesCountSeparately(t *testing.T) {
	g := &bulkGit{}
	a := newBulkApp(t, g, "alpha", "beta")
	fetch := startBulk(t, a, "F")
	g.fail = map[string]error{"/alpha": errors.New("conflict"), "/beta": errors.New("conflict")}
	pull := startBulk(t, a, "P")

	a.Update(fetch[0])
	assertExactStatus(t, a, "fetch alpha done")
	a.Update(pull[0])
	assertExactStatus(t, a, "pull alpha (error)")
	clearFetch := mustSchedule(t, a, fetch[1])
	assertExactStatus(t, a, "Bulk fetch complete: 2 ok")
	clearPull := mustSchedule(t, a, pull[1])
	assertExactStatus(t, a, "Bulk pull complete: 0 ok, 2 failed (alpha, beta)")
	if len(a.bulkBatches) != 0 {
		t.Errorf("finished batches still tracked: %v", a.bulkBatches)
	}

	a.Update(clearFetch)
	assertExactStatus(t, a, "Bulk pull complete: 0 ok, 2 failed (alpha, beta)")
	a.Update(clearPull)
	assertExactStatus(t, a, "")
}

func TestBulkResultsUpdateVerification(t *testing.T) {
	const (
		checking    = mainscreen.Checking
		verified    = mainscreen.Verified
		remoteError = mainscreen.RemoteError
	)
	for _, tc := range []struct {
		key    string
		before mainscreen.VerificationState
		err    error
		want   mainscreen.VerificationState
	}{
		{"F", checking, nil, verified},
		{"F", verified, errors.New("offline"), remoteError},
		{"P", checking, nil, verified},
		{"P", verified, errors.New("offline"), remoteError},
		{"D", checking, nil, checking},
		{"D", verified, errors.New("dirty"), verified},
	} {
		t.Run(fmt.Sprintf("%s err=%v", tc.key, tc.err), func(t *testing.T) {
			a := newBulkApp(t, &bulkGit{fail: map[string]error{"/alpha": tc.err}}, "alpha")
			a.mainScreen.SetVerification("/alpha", tc.before)
			deliverBulk(a, startBulk(t, a, tc.key))
			if got := a.mainScreen.Verification("/alpha"); got != tc.want {
				t.Errorf("verification = %v, want %v", got, tc.want)
			}
		})
	}
}

// A row can turn into a remote error after its bulk operation was started, for
// example through a discovery fetch that fails first.
func TestBulkResultAfterRemoteError(t *testing.T) {
	for key, want := range map[string]mainscreen.VerificationState{
		"F": mainscreen.Verified,
		"P": mainscreen.Verified,
		"D": mainscreen.RemoteError,
	} {
		a := newBulkApp(t, &bulkGit{}, "alpha")
		ticks := startBulk(t, a, key)
		a.mainScreen.SetVerification("/alpha", mainscreen.RemoteError)
		deliverBulk(a, ticks)
		if got := a.mainScreen.Verification("/alpha"); got != want {
			t.Errorf("%s: verification = %v, want %v", key, got, want)
		}
	}
}

// deliverBulk delivers ticks and the repo updates their refreshes produce.
func deliverBulk(a *App, ticks []common.BulkOperationTickMsg) {
	for _, tick := range ticks {
		_, cmd := a.Update(tick)
		for _, msg := range collect(cmd) {
			a.Update(msg)
		}
	}
}

func TestBulkRemoteOperationRetriesFailedRows(t *testing.T) {
	for _, key := range []string{"F", "P"} {
		t.Run(key, func(t *testing.T) {
			offline := errors.New("offline")
			g := &bulkGit{fail: map[string]error{"/alpha": offline, "/beta": offline}}
			a := newBulkApp(t, g, "alpha", "beta")
			a.mainScreen.AddCachedRepo(git.RepoInfo{Path: "/cached", Name: "cached"})
			assertStates := func(want mainscreen.VerificationState) {
				t.Helper()
				for _, path := range []string{"/alpha", "/beta"} {
					if got := a.mainScreen.Verification(path); got != want {
						t.Errorf("%s verification = %v, want %v", path, got, want)
					}
				}
			}

			deliverBulk(a, startBulk(t, a, key))
			assertStates(mainscreen.RemoteError)

			g.fail = nil
			ticks := startBulk(t, a, key)
			var paths []string
			for _, tick := range ticks {
				paths = append(paths, tick.Path)
				if tick.Total != 2 {
					t.Errorf("%s total = %d, want 2", tick.Path, tick.Total)
				}
			}
			if want := []string{"/alpha", "/beta"}; !slices.Equal(paths, want) {
				t.Errorf("retried %v, want %v", paths, want)
			}
			deliverBulk(a, ticks)
			assertStates(mainscreen.Verified)
			if got := a.mainScreen.Verification("/cached"); got != mainscreen.Unverified {
				t.Errorf("cached row verification = %v, want unverified", got)
			}
		})
	}
}

func TestBulkSwitchSkipsOnlyUnreadRows(t *testing.T) {
	a := newBulkApp(t, &bulkGit{}, "alpha", "beta")
	a.mainScreen.SetVerification("/alpha", mainscreen.RemoteError)
	a.mainScreen.AddCachedRepo(git.RepoInfo{Path: "/cached", Name: "cached", Branch: "topic", DefaultBranch: "main"})
	ticks := startBulk(t, a, "D")
	var paths []string
	for _, tick := range ticks {
		paths = append(paths, tick.Path)
	}
	if want := []string{"/alpha", "/beta"}; !slices.Equal(paths, want) || ticks[0].Total != 2 {
		t.Errorf("switch ticks = %+v, want %v", ticks, want)
	}
}
