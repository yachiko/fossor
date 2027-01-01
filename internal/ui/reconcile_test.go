package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/yachiko/fossor/internal/git"
	"github.com/yachiko/fossor/internal/ui/common"
	"github.com/yachiko/fossor/internal/ui/mainscreen"
)

var errOffline = errors.New("offline")

// remoteGit is a fake whose checkouts are on topic, three commits behind a
// remote they only learn about by fetching. Local detection finds main as the
// default branch, while the remote says trunk.
type remoteGit struct {
	git.Git
	mu       sync.Mutex
	family   string // common git dir shared by all checkouts, if set
	branches map[string]string
	fetched  map[string]bool // by coordinator key
	fetchErr map[string]error
	fetches  []string
	reads    int
}

func newRemoteGit() *remoteGit {
	return &remoteGit{branches: make(map[string]string), fetched: make(map[string]bool), fetchErr: make(map[string]error)}
}

func (g *remoteGit) key(path string) string {
	return git.RepoInfo{Path: path, CommonGitDir: g.family}.CoordinatorKey()
}

func (g *remoteGit) GetRepoInfo(_ context.Context, path string) (git.RepoInfo, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.reads++
	info := git.RepoInfo{Path: path, Name: filepath.Base(path), CommonGitDir: g.family, Branch: "topic", DefaultBranch: "main", Status: git.StatusNonDefault}
	if branch, ok := g.branches[path]; ok {
		info.Branch = branch
	}
	if g.fetched[g.key(path)] {
		info.Behind = 3
	}
	if info.Branch == info.DefaultBranch {
		info.Status = git.StatusUpToDate
		if info.Behind > 0 {
			info.Status = git.StatusBehind
		}
	}
	return info, nil
}

func (g *remoteGit) RefreshStatus(ctx context.Context, repo git.RepoInfo) (git.RepoInfo, error) {
	info, err := g.GetRepoInfo(ctx, repo.Path)
	return info.KeepConfirmedDefault(repo), err
}

func (g *remoteGit) Fetch(ctx context.Context, path string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.fetches = append(g.fetches, path)
	if err := g.fetchErr[path]; err != nil {
		return err
	}
	g.fetched[g.key(path)] = true
	return ctx.Err()
}

func (g *remoteGit) Pull(ctx context.Context, path string) (string, error) {
	return "", g.Fetch(ctx, path)
}

func (g *remoteGit) SwitchBranch(_ context.Context, path, branch string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.branches[path] = branch
	return "", nil
}

func (g *remoteGit) GetRemoteDefaultBranch(context.Context, string) (string, error) {
	return "trunk", nil
}

func (g *remoteGit) fetchCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.fetches)
}

// scan drives an App through a scan whose discovery results the test supplies.
type scan struct {
	t         *testing.T
	a         *App
	g         *remoteGit
	completed int // times "Scan complete" was shown
}

func instantFollowUps(t *testing.T) {
	t.Helper()
	instantStatusClear(t)
	retry, save := fetchRetryDelay, cacheSaveDelay
	fetchRetryDelay, cacheSaveDelay = time.Millisecond, 0
	t.Cleanup(func() { fetchRetryDelay, cacheSaveDelay = retry, save })
}

// newScan returns a scan that has delivered the local results of paths.
func newScan(t *testing.T, g *remoteGit, paths ...string) *scan {
	t.Helper()
	useTempCache(t)
	instantFollowUps(t)
	a := NewApp(g, t.TempDir(), false, false, true, "")
	a.liveRepos, a.localRepos = make(map[string]git.RepoInfo), make(map[string]git.RepoInfo)
	a.discoveryGeneration, a.discovering = 1, true
	s := &scan{t: t, a: a, g: g}
	s.update(tea.WindowSizeMsg{Width: 120, Height: 30})
	for _, path := range paths {
		s.update(s.result(path, true))
	}
	s.update(common.DiscoveryCompleteMsg{LocalDone: true, DiscoveryGeneration: 1, Ch: closedDiscovery()})
	return s
}

// result returns a discovery result with the status as it is now.
func (s *scan) result(path string, local bool) common.RepoDiscoveredMsg {
	repo, _ := s.g.GetRepoInfo(context.Background(), path)
	return common.RepoDiscoveredMsg{Repo: repo, Path: path, Local: local, DiscoveryGeneration: 1, Ch: closedDiscovery()}
}

func (s *scan) skipped(path string) common.RepoDiscoveredMsg {
	return common.RepoDiscoveredMsg{Path: path, Skipped: true, DiscoveryGeneration: 1, Ch: closedDiscovery()}
}

// fetchResult performs the discovery fetch of path and returns its result,
// with trunk newly confirmed if the fetch succeeded.
func (s *scan) fetchResult(path string) common.RepoDiscoveredMsg {
	revision, _, err := s.a.coordinator.Run(context.Background(), s.g.key(path), false, func(ctx context.Context) error {
		return s.g.Fetch(ctx, path)
	})
	msg := s.result(path, false)
	msg.Revision, msg.FetchErr = revision, err
	if err == nil {
		msg.Repo = msg.Repo.KeepConfirmedDefault(git.RepoInfo{DefaultBranch: "trunk", DefaultBranchCheckedAt: confirmedAt})
	}
	return msg
}

var progressCounts = regexp.MustCompile(`(\d+)/(\d+)`)

// update delivers one message and checks the status bar.
func (s *scan) update(msg tea.Msg) tea.Cmd {
	s.t.Helper()
	seq := s.a.statusSeq
	_, cmd := s.a.Update(msg)
	line := ansi.Strip(statusLine(s.t, s.a))
	if s.a.statusSeq != seq && strings.Contains(line, "Scan complete") {
		s.completed++
	}
	if s.a.refreshDone > s.a.refreshTotal {
		s.t.Errorf("after %T: refreshed %d/%d", msg, s.a.refreshDone, s.a.refreshTotal)
	}
	if m := progressCounts.FindStringSubmatch(line); m != nil {
		if want := fmt.Sprintf("%d/%d", s.a.refreshDone, s.a.refreshTotal); m[0] != want || !s.a.discovering {
			s.t.Errorf("after %T: status line %q, want counts %s of a running scan", msg, line, want)
		}
	}
	return cmd
}

// run delivers everything cmd leads to. The end of discovery is delivered by
// complete instead, because every test message carries a closed channel.
func (s *scan) run(cmd tea.Cmd) {
	s.t.Helper()
	for _, msg := range collect(cmd) {
		if _, ok := msg.(common.DiscoveryCompleteMsg); !ok {
			s.run(s.update(msg))
		}
	}
}

func (s *scan) send(msg tea.Msg) { s.t.Helper(); s.run(s.update(msg)) }

func (s *scan) complete() {
	s.t.Helper()
	s.send(common.DiscoveryCompleteMsg{Complete: true, DiscoveryGeneration: 1})
}

// action performs the main screen action bound to key on path and returns its
// undelivered messages.
func (s *scan) action(key, path string) []tea.Msg {
	s.t.Helper()
	for range s.a.mainScreen.Repos {
		if repo, _ := s.a.mainScreen.SelectedRepo(); repo.Path == path {
			return collect(pressKey(s.a, key))
		}
		pressKey(s.a, "j")
	}
	s.t.Fatalf("cannot select %s", path)
	return nil
}

func (s *scan) act(key, path string) {
	s.t.Helper()
	pressKey(s.a, "g")
	for _, msg := range s.action(key, path) {
		s.send(msg)
	}
}

func (s *scan) assertState(path string, want mainscreen.VerificationState) {
	s.t.Helper()
	if got := s.a.mainScreen.Verification(path); got != want {
		s.t.Errorf("%s verification = %v, want %v", path, got, want)
	}
}

// assertRow checks the row and that the cache snapshot is identical to it.
func (s *scan) assertRow(path, branch, defaultBranch string, behind int) {
	s.t.Helper()
	row := s.a.mainScreen.Repo(path)
	if row.Branch != branch || row.DefaultBranch != defaultBranch || row.Behind != behind {
		s.t.Errorf("row = %s (default %s) behind %d, want %s (default %s) behind %d",
			row.Branch, row.DefaultBranch, row.Behind, branch, defaultBranch, behind)
	}
	if cached := s.a.localRepos[path]; cached != row {
		s.t.Errorf("cache snapshot = %+v, want the row %+v", cached, row)
	}
}

func (s *scan) assertFinished() {
	s.t.Helper()
	if s.a.discovering || len(s.a.unsettled) != 0 || s.a.refreshDone != s.a.refreshTotal || s.completed != 1 {
		s.t.Errorf("scan: discovering %v, unsettled %v, refreshed %d/%d, completed %d times",
			s.a.discovering, s.a.unsettled, s.a.refreshDone, s.a.refreshTotal, s.completed)
	}
	for _, repo := range s.a.mainScreen.Repos {
		if s.a.mainScreen.Verification(repo.Path) == mainscreen.Checking {
			s.t.Errorf("%s is still checking", repo.Path)
		}
	}
}

func TestSkippedResultIsFetchedAfterLocalAction(t *testing.T) {
	for _, tc := range []struct {
		name          string
		err           error
		want          mainscreen.VerificationState
		defaultBranch string
		behind        int
	}{
		{"fetch succeeds", nil, mainscreen.Verified, "trunk", 3},
		{"fetch fails", errOffline, mainscreen.RemoteError, "main", 0},
	} {
		for _, skippedFirst := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/skipped first %v", tc.name, skippedFirst), func(t *testing.T) {
				g := newRemoteGit()
				g.fetchErr["/repo"] = tc.err
				s := newScan(t, g, "/repo")
				var followUp tea.Cmd
				switched := s.action("d", "/repo")
				if skippedFirst {
					followUp = s.update(s.skipped("/repo"))
				}
				for _, msg := range switched {
					s.send(msg)
				}
				s.assertState("/repo", mainscreen.Checking)
				if !skippedFirst {
					followUp = s.update(s.skipped("/repo"))
				}
				s.complete()
				assertStatus(t, s.a, "Refreshing remotes: 0/1")
				s.assertState("/repo", mainscreen.Checking)

				s.run(followUp)
				s.assertState("/repo", tc.want)
				s.assertRow("/repo", "main", tc.defaultBranch, tc.behind)
				s.assertFinished()
				if n := g.fetchCount(); n != 1 {
					t.Errorf("fetched %d times, want 1", n)
				}
			})
		}
	}
}

func TestSkippedResultAfterUserFetchNeedsNoRetry(t *testing.T) {
	for _, key := range []string{"f", "p", "F", "P"} {
		for _, tc := range []struct {
			err  error
			want mainscreen.VerificationState
		}{{nil, mainscreen.Verified}, {errOffline, mainscreen.RemoteError}} {
			for _, skippedFirst := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s err=%v/skipped first %v", key, tc.err, skippedFirst), func(t *testing.T) {
					g := newRemoteGit()
					g.fetchErr["/repo"] = tc.err
					s := newScan(t, g, "/repo")
					var followUp tea.Cmd
					if skippedFirst {
						followUp = s.update(s.skipped("/repo"))
					}
					s.act(key, "/repo")
					if !skippedFirst {
						followUp = s.update(s.skipped("/repo"))
					}
					s.complete()
					s.run(followUp)
					s.assertState("/repo", tc.want)
					s.assertFinished()
					if n := g.fetchCount(); n != 1 {
						t.Errorf("fetched %d times, want only the user's", n)
					}
				})
			}
		}
	}
}

// A retry waits for the running user operation and is repeated only when another
// one pre-empts it.
func TestRetryWaitsForUserOperations(t *testing.T) {
	g := newRemoteGit()
	s := newScan(t, g, "/repo")
	_, _, release, err := s.a.coordinator.Acquire(context.Background(), "/repo", true)
	if err != nil {
		t.Fatal(err)
	}
	s.update(s.skipped("/repo"))
	turn := make(chan tea.Msg, 1)
	go func() { turn <- s.a.awaitFetchTurn("/repo")() }()
	select {
	case msg := <-turn:
		t.Fatalf("got %#v while the user operation was running", msg)
	case <-time.After(50 * time.Millisecond):
	}
	release()
	if msg := <-turn; msg != (fetchTurnMsg{path: "/repo", generation: 1, ran: true}) {
		t.Fatalf("after the user operation got %#v", msg)
	}

	// Pre-empted again, once while waiting and once at the fetch itself.
	again := collect(s.update(fetchTurnMsg{path: "/repo", generation: 1}))
	if len(again) != 1 || g.fetchCount() != 0 {
		t.Fatalf("pre-empted turn led to %v and %d fetches", again, g.fetchCount())
	}
	skipped := s.skipped("/repo")
	skipped.FollowUp = true
	s.send(skipped)
	s.complete()
	s.assertState("/repo", mainscreen.Verified)
	s.assertFinished()
	if n := g.fetchCount(); n != 1 {
		t.Errorf("fetched %d times, want 1", n)
	}
}

// A discovery fetch and a switch overlap. Whichever result arrives first, and
// whether or not the action's own read saw the fetched refs, the row must end
// up the same.
func TestOvertakenResultIsReconciledInAnyOrder(t *testing.T) {
	for _, discoveryFirst := range []bool{false, true} {
		for _, readTimeKnown := range []bool{true, false} {
			t.Run(fmt.Sprintf("discovery first %v/read time known %v", discoveryFirst, readTimeKnown), func(t *testing.T) {
				g := newRemoteGit()
				s := newScan(t, g, "/repo")
				s.a.Update(common.SwitchToManageMsg{Repo: s.a.mainScreen.Repo("/repo")})
				s.a.screen = screenMain

				// Discovery reads the status on topic; the action reads it on
				// main, before the fetch.
				stale := s.result("/repo", true).Repo
				switched := s.action("d", "/repo")
				discovered := s.fetchResult("/repo")
				discovered.Repo.Branch = stale.Branch
				if !readTimeKnown { // as from the manage view
					for i, msg := range switched {
						if update, ok := msg.(common.RepoUpdatedMsg); ok {
							update.ReadAt = time.Time{}
							switched[i] = update
						}
					}
				}

				reads := g.reads
				if discoveryFirst {
					s.send(discovered)
				}
				for _, msg := range switched {
					s.send(msg)
				}
				if !discoveryFirst {
					s.assertState("/repo", mainscreen.Checking)
					followUp := s.update(discovered)
					s.assertRow("/repo", "main", "trunk", 0)
					s.run(followUp)
				}
				s.complete()

				s.assertState("/repo", mainscreen.Verified)
				s.assertRow("/repo", "main", "trunk", 3)
				s.assertFinished()
				if got := g.reads - reads; got != 1 {
					t.Errorf("re-read the status %d times, want 1", got)
				}
				if n := g.fetchCount(); n != 1 {
					t.Errorf("fetched %d times, want 1", n)
				}
				if got := s.a.manageModel.Repo.DefaultBranch; got != "trunk" {
					t.Errorf("manage view default branch = %q, want trunk", got)
				}
				saved := git.LoadDiscoveryCache(s.a.rootDir, false)
				if len(saved) != 1 || saved[0].DefaultBranch != "trunk" || !saved[0].DefaultBranchCheckedAt.Equal(confirmedAt) || saved[0].Branch != "main" {
					t.Errorf("saved cache = %+v, want main with trunk confirmed", saved)
				}
			})
		}
	}
}

func TestOvertakenFetchErrorIsShown(t *testing.T) {
	g := newRemoteGit()
	g.fetchErr["/repo"] = errOffline
	s := newScan(t, g, "/repo")
	discovered := s.fetchResult("/repo")
	s.act("d", "/repo")
	s.send(discovered)
	s.complete()
	s.assertState("/repo", mainscreen.RemoteError)
	s.assertRow("/repo", "main", "main", 0)
	s.assertFinished()
}

// The outcome of the later of two fetches decides, in any delivery order.
func TestLaterFetchDecidesVerification(t *testing.T) {
	for _, key := range []string{"f", "F"} {
		for _, userLater := range []bool{true, false} {
			for _, laterErr := range []error{nil, errOffline} {
				for _, userFirst := range []bool{true, false} {
					name := fmt.Sprintf("%s/user fetch later %v/later err %v/user result first %v", key, userLater, laterErr, userFirst)
					t.Run(name, func(t *testing.T) {
						g := newRemoteGit()
						s := newScan(t, g, "/repo")
						earlierErr, want := errOffline, mainscreen.Verified
						if laterErr != nil {
							earlierErr, want = nil, mainscreen.RemoteError
						}
						var discovered common.RepoDiscoveredMsg
						var user []tea.Msg
						g.fetchErr["/repo"] = earlierErr
						if userLater {
							discovered = s.fetchResult("/repo")
							g.fetchErr["/repo"] = laterErr
							user = s.action(key, "/repo")
						} else {
							user = s.action(key, "/repo")
							g.fetchErr["/repo"] = laterErr
							discovered = s.fetchResult("/repo")
						}
						if !userFirst {
							s.send(discovered)
						}
						for _, msg := range user {
							s.send(msg)
						}
						if userFirst {
							s.send(discovered)
						}
						s.complete()
						s.assertState("/repo", want)
						s.assertRow("/repo", "topic", s.a.mainScreen.Repo("/repo").DefaultBranch, 3)
						s.assertFinished()
					})
				}
			}
		}
	}
}

// Manage view results carry no revision; they count as the latest operation.
func TestUnnumberedUserOutcomeWins(t *testing.T) {
	for _, failed := range []bool{true, false} {
		g := newRemoteGit()
		s := newScan(t, g, "/repo")
		want := mainscreen.Verified
		if failed {
			want = mainscreen.RemoteError
		} else {
			g.fetchErr["/repo"] = errOffline
		}
		discovered := s.fetchResult("/repo")
		update := common.RepoUpdatedMsg{Repo: s.result("/repo", true).Repo, Verified: !failed, RemoteError: failed, Source: common.RepoUpdateUserAction}
		s.send(update)
		s.send(discovered)
		s.complete()
		s.assertState("/repo", want)
		s.assertFinished()
	}
}

// A user action that completes while a follow-up is reading the status makes
// that read stale, so it is repeated rather than shown.
func TestActionDuringFollowUpRepeatsTheRead(t *testing.T) {
	g := newRemoteGit()
	s := newScan(t, g, "/repo")
	local := common.RepoUpdatedMsg{Repo: s.result("/repo", true).Repo, Source: common.RepoUpdateUserAction}
	s.send(local)
	followUp := collect(s.update(s.fetchResult("/repo")))
	s.act("d", "/repo")
	for _, msg := range followUp {
		if _, ok := msg.(common.DiscoveryCompleteMsg); !ok {
			s.send(msg)
		}
	}
	s.complete()
	s.assertState("/repo", mainscreen.Verified)
	s.assertRow("/repo", "trunk", "trunk", 3)
	s.assertFinished()
}

func TestOvertakenLocalResultKeepsNewerRow(t *testing.T) {
	g := newRemoteGit()
	s := newScan(t, g)
	s.a.mainScreen.AddCachedRepo(git.RepoInfo{Path: "/repo", Name: "repo", DefaultBranch: "main"})
	local := s.result("/repo", true) // read before the pull
	s.act("p", "/repo")
	s.update(local)
	s.assertState("/repo", mainscreen.Verified)
	s.assertRow("/repo", "topic", "main", 3)
	s.send(s.fetchResult("/repo"))
	s.complete()
	s.assertState("/repo", mainscreen.Verified)
	s.assertRow("/repo", "topic", "trunk", 3)
	s.assertFinished()
}

func TestCancelledScanDoesNotRetry(t *testing.T) {
	g := newRemoteGit()
	s := newScan(t, g, "/a", "/b")
	pending := s.update(s.skipped("/a"))
	s.update(common.QuitMsg{})
	s.run(pending)
	s.send(s.skipped("/b"))
	if n := g.fetchCount(); n != 0 {
		t.Errorf("fetched %d times after quitting", n)
	}
}

// Everything that can happen to a row in one scan, with the remaining work run
// only after discovery has delivered its last result.
func TestNoRowIsCheckingAfterMixedScan(t *testing.T) {
	g := newRemoteGit()
	g.fetchErr["/failed"] = errOffline
	g.fetchErr["/skipped-failing"] = errOffline
	s := newScan(t, g, "/ok", "/failed", "/skipped", "/skipped-failing", "/skipped-fetched", "/overtaken", "/overtaken-late")
	var pending []tea.Cmd
	discover := func(msg common.RepoDiscoveredMsg) { pending = append(pending, s.update(msg)) }

	discover(s.fetchResult("/ok"))
	discover(s.fetchResult("/failed"))
	s.act("d", "/skipped")
	discover(s.skipped("/skipped"))
	discover(s.skipped("/skipped-failing"))
	s.act("f", "/skipped-fetched")
	discover(s.skipped("/skipped-fetched"))
	overtaken := s.fetchResult("/overtaken")
	s.act("d", "/overtaken")
	discover(overtaken)
	late := s.action("d", "/overtaken-late")
	discover(s.fetchResult("/overtaken-late"))
	for _, msg := range late {
		pending = append(pending, s.update(msg))
	}
	s.complete()
	if s.completed != 0 {
		t.Error("scan completed while rows were still checking")
	}
	s.run(tea.Batch(pending...))

	s.assertFinished()
	for path, want := range map[string]mainscreen.VerificationState{
		"/ok": mainscreen.Verified, "/failed": mainscreen.RemoteError,
		"/skipped": mainscreen.Verified, "/skipped-failing": mainscreen.RemoteError, "/skipped-fetched": mainscreen.Verified,
		"/overtaken": mainscreen.Verified, "/overtaken-late": mainscreen.Verified,
	} {
		s.assertState(path, want)
		behind, branch := 3, "topic"
		if want == mainscreen.RemoteError {
			behind = 0
		}
		if path == "/skipped" || strings.HasPrefix(path, "/overtaken") {
			branch = "main"
		}
		s.assertRow(path, branch, s.a.mainScreen.Repo(path).DefaultBranch, behind)
	}
}

// pump runs commands concurrently, as Bubble Tea does, and delivers their
// messages until none is left.
type pump struct {
	s       *scan
	msgs    chan tea.Msg
	pending sync.WaitGroup
}

func (p *pump) start(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	p.pending.Go(func() { p.exec(cmd) })
}

func (p *pump) exec(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, c := range batch {
			p.start(c)
		}
		return
	}
	if v := reflect.ValueOf(msg); v.IsValid() && v.Type().ConvertibleTo(reflect.TypeFor[[]tea.Cmd]()) {
		for _, c := range v.Convert(reflect.TypeFor[[]tea.Cmd]()).Interface().([]tea.Cmd) {
			p.exec(c)
		}
		return
	}
	if msg != nil {
		p.pending.Add(1) // released once the message has been processed
		p.msgs <- msg
	}
}

func (p *pump) drain() {
	done := make(chan struct{})
	go func() {
		p.pending.Wait()
		close(done)
	}()
	timeout := time.After(30 * time.Second)
	for {
		select {
		case msg := <-p.msgs:
			p.start(p.s.update(msg))
			p.pending.Done()
		case <-done:
			return
		case <-timeout:
			p.s.t.Fatal("scan did not come to rest")
		}
	}
}

// startScan starts real discovery over checkouts with the given names.
func startScan(t *testing.T, g *remoteGit, noFetch bool, names ...string) (*pump, string) {
	t.Helper()
	useTempCache(t)
	instantFollowUps(t)
	root := t.TempDir()
	for _, name := range names {
		if err := os.MkdirAll(filepath.Join(root, name, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	a := NewApp(g, root, false, noFetch, true, "")
	p := &pump{s: &scan{t: t, a: a, g: g}, msgs: make(chan tea.Msg, 256)}
	p.s.update(tea.WindowSizeMsg{Width: 120, Height: 30})
	p.start(a.startDiscovery())
	return p, root
}

// A user fetch in one worktree makes the coordinator skip the queued discovery
// fetches of the whole family.
func TestWorktreeFamilyIsVerifiedAfterUserFetch(t *testing.T) {
	for _, skippedFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("skipped first %v", skippedFirst), func(t *testing.T) {
			g := newRemoteGit()
			g.family = "/family"
			paths := []string{"/four", "/one", "/three", "/two"}
			s := newScan(t, g, paths...)
			var followUps []tea.Cmd
			skipAll := func() {
				for _, path := range paths {
					followUps = append(followUps, s.update(s.skipped(path)))
				}
			}
			if skippedFirst {
				skipAll()
			}
			s.act("f", "/one")
			if !skippedFirst {
				skipAll()
			}
			s.complete()
			s.run(tea.Batch(followUps...))

			s.assertFinished()
			for _, path := range paths {
				s.assertState(path, mainscreen.Verified)
				s.assertRow(path, "topic", s.a.mainScreen.Repo(path).DefaultBranch, 3)
			}
			if n := g.fetchCount(); n != len(paths) {
				t.Errorf("fetched %d times, want once per worktree", n)
			}
		})
	}
}

func TestNoFetchScanNeverFetches(t *testing.T) {
	g := newRemoteGit()
	p, root := startScan(t, g, true, "one", "two")
	p.drain()
	for _, msg := range p.s.action("d", filepath.Join(root, "two")) {
		p.s.send(msg)
	}
	p.s.assertFinished()
	p.s.assertState(filepath.Join(root, "one"), mainscreen.Verified)
	p.s.assertState(filepath.Join(root, "two"), mainscreen.Verified)
	if n := g.fetchCount(); n != 0 {
		t.Errorf("fetched %d times with --no-fetch", n)
	}
}

func TestRealDiscoveryCompletesOnce(t *testing.T) {
	g := newRemoteGit()
	p, root := startScan(t, g, false, "one", "two", "three")
	p.drain()
	p.s.assertFinished()
	for _, name := range []string{"one", "two", "three"} {
		p.s.assertState(filepath.Join(root, name), mainscreen.Verified)
		p.s.assertRow(filepath.Join(root, name), "topic", "trunk", 3)
	}
	if n := g.fetchCount(); n != 3 {
		t.Errorf("fetched %d times, want 3", n)
	}
}
