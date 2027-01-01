package ui

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/yachiko/fossor/internal/git"
	"github.com/yachiko/fossor/internal/ui/common"
	"github.com/yachiko/fossor/internal/ui/mainscreen"
)

func queuedDiscovery(results ...git.DiscoveryResult) chan git.DiscoveryResult {
	ch := make(chan git.DiscoveryResult, len(results)+1)
	for _, result := range results {
		ch <- result
	}
	return ch
}

func localResult(path string) git.DiscoveryResult {
	return git.DiscoveryResult{Repo: git.RepoInfo{Path: path, Name: path}, Path: path, Local: true}
}

func remoteResult(path string) git.DiscoveryResult {
	result := localResult(path)
	result.Local = false
	return result
}

// describe summarises what one receive from the discovery channel returned.
func describe(msg tea.Msg) string {
	one := func(r common.RepoDiscoveredMsg) string {
		if r.Local {
			return r.Path + "/local"
		}
		return r.Path + "/remote"
	}
	end := func(e common.DiscoveryCompleteMsg) string {
		return fmt.Sprintf("end(local %v, complete %v)", e.LocalDone, e.Complete)
	}
	switch msg := msg.(type) {
	case common.RepoDiscoveredMsg:
		return one(msg)
	case common.DiscoveryCompleteMsg:
		return end(msg)
	case common.DiscoveryBatchMsg:
		var parts []string
		for _, r := range msg.Results {
			parts = append(parts, one(r))
		}
		if msg.End != nil {
			parts = append(parts, end(*msg.End))
		}
		return "[" + strings.Join(parts, " ") + "]"
	}
	return fmt.Sprintf("%#v", msg)
}

func assertReceives(t *testing.T, ch <-chan git.DiscoveryResult, limit int, want ...string) {
	t.Helper()
	for i, w := range want {
		if got := describe(receiveDiscovery(ch, 1, limit)); got != w {
			t.Fatalf("message %d = %s, want %s", i, got, w)
		}
	}
}

func TestQueuedResultsAreReceivedTogether(t *testing.T) {
	done := git.DiscoveryResult{LocalDone: true}
	a, b, c := localResult("a"), localResult("b"), remoteResult("a")

	ch := queuedDiscovery(a, b, c)
	assertReceives(t, ch, 10, "[a/local b/local a/remote]")

	// The bound splits the queue without losing anything.
	ch = queuedDiscovery(a, b, c, remoteResult("b"), done)
	close(ch)
	assertReceives(t, ch, 2, "[a/local b/local]", "[a/remote b/remote]", "end(local true, complete false)", "end(local false, complete true)")

	// The end of the local scan and a closed channel end a batch.
	ch = queuedDiscovery(a, done, c)
	close(ch)
	assertReceives(t, ch, 10, "[a/local end(local true, complete false)]", "[a/remote end(local false, complete true)]", "end(local false, complete true)")
}

func TestLoneResultIsReceivedImmediately(t *testing.T) {
	ch := queuedDiscovery(localResult("a"))
	got := make(chan tea.Msg, 1)
	go func() { got <- waitForDiscovery(ch, 1)() }() // the channel stays open and empty
	select {
	case msg := <-got:
		if _, ok := msg.(common.RepoDiscoveredMsg); !ok {
			t.Errorf("got %s, want the result as its own message", describe(msg))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a lone result waited for more")
	}
}

func TestWaitForDiscoveryIsBounded(t *testing.T) {
	var results []git.DiscoveryResult
	for i := range maxDiscoveryBatch + 2 {
		results = append(results, localResult(fmt.Sprint(i)))
	}
	ch := queuedDiscovery(results...)
	first := waitForDiscovery(ch, 1)().(common.DiscoveryBatchMsg)
	second := waitForDiscovery(ch, 1)().(common.DiscoveryBatchMsg)
	if len(first.Results) != maxDiscoveryBatch || len(second.Results) != 2 || second.Results[0].Path != fmt.Sprint(maxDiscoveryBatch) {
		t.Errorf("received %d and %d results, want %d and the remaining 2", len(first.Results), len(second.Results), maxDiscoveryBatch)
	}
}

func TestCancelledDiscoveryEndsWithinBatch(t *testing.T) {
	useTempCache(t)
	a := newDiscoveringApp()
	a.discovering = true
	ch := queuedDiscovery(localResult("/a"), localResult("/b"))
	close(ch) // discovery stops without LocalDone when it is cancelled
	a.Update(common.QuitMsg{})
	a.Update(waitForDiscovery(ch, 0)())
	if a.discovering || a.discovered != 2 || a.localDone {
		t.Errorf("discovering %v, %d discovered, local scan done %v; want a stopped, incomplete scan with 2", a.discovering, a.discovered, a.localDone)
	}
	if got := git.LoadDiscoveryCache("/repos", false); got != nil {
		t.Errorf("cancelled scan saved %v", got)
	}
}

func TestResultsOfEarlierScanAreDropped(t *testing.T) {
	useTempCache(t)
	a := newDiscoveringApp()
	a.discovering = true
	a.discoveryGeneration = 2
	for _, results := range [][]git.DiscoveryResult{
		{localResult("/a")},
		{localResult("/a"), remoteResult("/a")},
		{localResult("/a"), {LocalDone: true}},
		{{LocalDone: true}},
	} {
		ch := queuedDiscovery(results...)
		_, cmd := a.Update(waitForDiscovery(ch, 1)())
		// The earlier scan must still be drained, or its workers stay blocked.
		close(ch)
		msgs := collect(cmd)
		if len(msgs) != 1 || describe(msgs[0]) != "end(local false, complete true)" {
			t.Fatalf("stale results led to %v, want the next receive only", msgs)
		}
		if _, cmd := a.Update(msgs[0]); cmd != nil {
			t.Error("the end of an earlier scan returned a command")
		}
	}
	if !a.discovering || a.localDone || a.discovered != 0 || a.mainScreen.HasRepo("/a") {
		t.Errorf("an earlier scan changed the current one: discovering %v, local done %v, %d discovered", a.discovering, a.localDone, a.discovered)
	}
}

func TestSelectionFollowsRowAcrossReorderingBatch(t *testing.T) {
	a := newDiscoveringApp()
	a.discovering = true
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	a.Update(waitForDiscovery(queuedDiscovery(localResult("/c"), localResult("/d"), localResult("/e")), 0)())
	pressKey(a, "5") // by changes
	pressKey(a, "g")
	pressKey(a, "j")
	moved := remoteResult("/d")
	moved.Repo.Changes = 9
	a.Update(waitForDiscovery(queuedDiscovery(moved, localResult("/a"), remoteResult("/c"), localResult("/b")), 0)())

	var order []string
	for _, repo := range a.mainScreen.Repos {
		order = append(order, repo.Path)
	}
	if want := []string{"/c", "/e", "/a", "/b", "/d"}; !slices.Equal(order, want) {
		t.Errorf("rows = %v, want %v", order, want)
	}
	if repo, _ := a.mainScreen.SelectedRepo(); repo.Path != "/d" {
		t.Errorf("selected %q, want /d", repo.Path)
	}
}

// step is a run of discovery results followed by something else that happens.
type step struct {
	results []git.DiscoveryResult
	keys    string
	update  *common.RepoUpdatedMsg
}

// randomScan returns cached rows and a scan in which some of them are gone. Every
// repository's local result precedes its remote one; results may fail or be
// skipped, and some repositories belong to worktree families.
func randomScan(rng *rand.Rand) (cached []git.RepoInfo, steps []step) {
	repo := func(i int) git.RepoInfo {
		r := git.RepoInfo{
			Path: fmt.Sprintf("/r/%02d", i), Name: fmt.Sprintf("n%d", rng.IntN(8)), Branch: "main", DefaultBranch: "main",
			Ahead: rng.IntN(2), Behind: rng.IntN(3), Changes: rng.IntN(3), Status: git.RepoStatus(1 + rng.IntN(int(git.StatusError))),
		}
		if i%4 == 0 {
			r.CommonGitDir = fmt.Sprintf("/family/%d", i%3)
			r.LinkedWorktree = i != 0
		}
		return r
	}
	var queue []git.DiscoveryResult
	for i := range 30 {
		if rng.IntN(2) == 0 {
			cached = append(cached, repo(i))
		}
		if rng.IntN(5) == 0 {
			continue // not found by this scan
		}
		local := git.DiscoveryResult{Repo: repo(i), Local: true}
		local.Path = local.Repo.Path
		remote := git.DiscoveryResult{Path: local.Path, Revision: uint64(rng.IntN(3))}
		switch rng.IntN(5) {
		case 0:
			remote.Skipped = true
		case 1:
			remote.Repo, remote.FetchErr = local.Repo, fmt.Errorf("fetch of %s failed", local.Path)
		default:
			remote.Repo = repo(i)
			remote.Repo.DefaultBranch, remote.Repo.DefaultBranchCheckedAt = "trunk", confirmedAt
		}
		at := rng.IntN(len(queue) + 1)
		queue = slices.Insert(queue, at, local)
		queue = slices.Insert(queue, at+1+rng.IntN(len(queue)-at), remote)
	}
	last := -1
	for i, result := range queue {
		if result.Local {
			last = i
		}
	}
	queue = slices.Insert(queue, last+1, git.DiscoveryResult{LocalDone: true})

	keys := []string{"1", "2", "3", "4", "5", "6", "t", "t", " ", "j", "jjj", "k", "G", "g"}
	for len(queue) > 0 {
		n := min(1+rng.IntN(25), len(queue))
		s := step{results: queue[:n]}
		queue = queue[n:]
		for range rng.IntN(3) {
			s.keys += keys[rng.IntN(len(keys))]
		}
		if rng.IntN(3) > 0 {
			s.update = &common.RepoUpdatedMsg{Repo: repo(rng.IntN(30)), Source: common.RepoUpdateUserAction, Revision: uint64(rng.IntN(4))}
			s.update.Verified = rng.IntN(3) == 0
			s.update.RemoteError = !s.update.Verified && rng.IntN(2) == 0
			s.update.Err = fmt.Errorf("update %d failed", len(steps))
		}
		steps = append(steps, s)
	}
	return cached, steps
}

// playScan plays a scan with at most size results per message, or a random
// number if size is 0. It returns everything observable after each step.
func playScan(t *testing.T, seed uint64, size int) []string {
	useTempCache(t)
	sizes := rand.New(rand.NewPCG(seed, 1))
	cached, steps := randomScan(rand.New(rand.NewPCG(seed, 0)))

	a := NewApp(newRemoteGit(), "/r", false, false, true, "")
	a.liveRepos, a.localRepos = make(map[string]git.RepoInfo), make(map[string]git.RepoInfo)
	a.discoveryGeneration, a.discovering = 1, true
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 60}) // no scrolling
	paintCache(a, cached)

	// Times differ between runs; only the fixed one matters.
	row := func(r git.RepoInfo) string {
		if !r.DefaultBranchCheckedAt.IsZero() && !r.DefaultBranchCheckedAt.Equal(confirmedAt) {
			r.DefaultBranchCheckedAt = time.Unix(1, 0)
		}
		r.DefaultBranchCheckedAt = r.DefaultBranchCheckedAt.UTC()
		return fmt.Sprintf("%+v", r)
	}
	followUp := func(msg tea.Msg) string {
		if m, ok := msg.(common.RepoDiscoveredMsg); ok {
			return fmt.Sprintf("result %s skipped=%v revision=%d err=%v %s", m.Path, m.Skipped, m.Revision, m.FetchErr, row(m.Repo))
		}
		return fmt.Sprintf("%T%+v", msg, msg)
	}
	var log []string
	snapshot := func(where string) {
		log = append(log, "--- "+where)
		for _, r := range a.mainScreen.Repos {
			log = append(log, fmt.Sprintf("row %s verification=%v reason=%q", row(r), a.mainScreen.Verification(r.Path), a.mainScreen.RemoteErrorReason(r.Path)))
		}
		selected, ok := a.mainScreen.SelectedRepo()
		log = append(log, fmt.Sprintf("selected %q %v", selected.Path, ok),
			fmt.Sprintf("found %d, refreshed %d/%d, unsettled %v, running %v", a.discovered, a.refreshDone, a.refreshTotal, a.unsettled, a.discovering))
		for _, path := range slices.Sorted(maps.Keys(a.localRepos)) {
			log = append(log, "cache "+row(a.localRepos[path]))
		}
		log = append(log, strings.Split(a.View(), "\n")...)
	}

	var pending []tea.Msg
	update := func(msg tea.Msg) {
		_, cmd := a.Update(msg)
		for _, next := range collect(cmd) {
			// Receives are supplied below and end at the closed channel here.
			if _, receive := next.(common.DiscoveryCompleteMsg); !receive && next != nil {
				pending = append(pending, next)
			}
		}
	}
	deliver := func() {
		for len(pending) > 0 {
			// Commands run concurrently, so their order does not matter.
			slices.SortStableFunc(pending, func(a, b tea.Msg) int { return strings.Compare(followUp(a), followUp(b)) })
			msgs := pending
			pending = nil
			for _, msg := range msgs {
				log = append(log, "follow-up "+followUp(msg))
				update(msg)
			}
		}
	}
	closed := closedDiscovery()
	for i, s := range steps {
		ch := queuedDiscovery(s.results...)
		for len(ch) > 0 {
			limit := size
			if size == 0 {
				limit = 1 + sizes.IntN(12)
			}
			msg := receiveDiscovery(ch, 1, limit)
			switch m := msg.(type) {
			case common.RepoDiscoveredMsg:
				m.Ch = closed
				msg = m
			case common.DiscoveryCompleteMsg:
				m.Ch = closed
				msg = m
			case common.DiscoveryBatchMsg:
				m.Ch = closed
				if m.End != nil {
					m.End.Ch = closed
				}
				msg = m
			}
			update(msg)
		}
		snapshot(fmt.Sprintf("step %d: results applied", i))
		if s.update != nil {
			update(*s.update)
		}
		for _, key := range s.keys {
			pressKey(a, string(key))
		}
		if i%2 == 0 {
			deliver()
		}
		snapshot(fmt.Sprintf("step %d: %q pressed", i, s.keys))
	}
	update(common.DiscoveryCompleteMsg{Complete: true, DiscoveryGeneration: 1})
	deliver()
	snapshot("end")
	if a.discovering {
		t.Error("scan did not finish")
	}
	for _, repo := range a.mainScreen.Repos {
		if a.mainScreen.Verification(repo.Path) == mainscreen.Checking {
			t.Errorf("%s is still checking", repo.Path)
		}
	}
	a.flushCache()
	saved := git.LoadDiscoveryCache("/r", false)
	slices.SortFunc(saved, func(a, b git.RepoInfo) int { return strings.Compare(a.Path, b.Path) })
	for _, repo := range saved {
		log = append(log, "saved "+row(repo))
	}
	return log
}

func TestBatchedDiscoveryEqualsOneByOne(t *testing.T) {
	instantFollowUps(t)
	for seed := range uint64(15) {
		t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) {
			want := playScan(t, seed, 1)
			for _, size := range []int{2, 7, 0, maxDiscoveryBatch} {
				got := playScan(t, seed, size)
				if reflect.DeepEqual(got, want) {
					continue
				}
				for i := range min(len(got), len(want)) {
					if got[i] != want[i] {
						where := ""
						for _, line := range want[:i] {
							if strings.HasPrefix(line, "---") {
								where = line
							}
						}
						t.Fatalf("seed %d, batches of %d, after %s:\n got %s\nwant %s", seed, size, where, got[i], want[i])
					}
				}
				t.Fatalf("seed %d, batches of %d: %d lines, want %d", seed, size, len(got), len(want))
			}
		})
	}
}
