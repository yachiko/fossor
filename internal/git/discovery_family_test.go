package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const familyTestTimeout = 10 * time.Second

// familyTestGit places every checkout named "family-*" in one worktree family.
type familyTestGit struct {
	*discoveryTestGit
	familyKey string
	upstreams map[string]string                            // by path; set before discovery
	fetchFn   func(ctx context.Context, path string) error // optional override

	mu              sync.Mutex
	fetchDone       map[familyKey]bool
	refreshed       map[string]int // by path
	refreshedBefore []string       // paths refreshed before their family's fetch ended
}

func newFamilyTestGit(root string) *familyTestGit {
	return &familyTestGit{
		discoveryTestGit: &discoveryTestGit{remoteDefault: "main"},
		familyKey:        filepath.Join(root, "family.git"),
		fetchDone:        make(map[familyKey]bool),
		refreshed:        make(map[string]int),
	}
}

func (g *familyTestGit) key(path string) string {
	if strings.HasPrefix(filepath.Base(path), "family-") {
		return g.familyKey
	}
	return path
}

func (g *familyTestGit) GetRepoInfo(ctx context.Context, path string) (RepoInfo, error) {
	info, err := g.discoveryTestGit.GetRepoInfo(ctx, path)
	info.CommonGitDir = g.key(path)
	info.Upstream = g.upstreams[path]
	return info, err
}

func (g *familyTestGit) FetchRemote(ctx context.Context, path, remote string) error {
	err := g.discoveryTestGit.FetchRemote(ctx, path, remote)
	if g.fetchFn != nil {
		err = g.fetchFn(ctx, path)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.fetchDone[familyKey{coordinator: g.key(path), remote: remote}] = true
	return err
}

func (g *familyTestGit) RefreshStatus(ctx context.Context, repo RepoInfo) (RepoInfo, error) {
	g.mu.Lock()
	g.refreshed[repo.Path]++
	if !g.fetchDone[familyKey{coordinator: repo.CoordinatorKey(), remote: repo.fetchRemote()}] {
		g.refreshedBefore = append(g.refreshedBefore, repo.Path)
	}
	g.mu.Unlock()
	return g.discoveryTestGit.RefreshStatus(ctx, repo)
}

func makeCheckouts(t *testing.T, root, prefix string, n int) []string {
	t.Helper()
	paths := make([]string, n)
	for i := range paths {
		paths[i] = filepath.Join(root, fmt.Sprintf("%s-%02d", prefix, i))
		if err := os.MkdirAll(filepath.Join(paths[i], ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return paths
}

// collectTerminals drains ch and returns the terminal results by path. It fails
// on a duplicate and if the channel does not close. onResult may be nil.
func collectTerminals(t *testing.T, ch <-chan DiscoveryResult, onResult func(DiscoveryResult)) map[string]DiscoveryResult {
	t.Helper()
	terminals := make(map[string]DiscoveryResult)
	deadline := time.After(familyTestTimeout)
	for {
		select {
		case result, ok := <-ch:
			if !ok {
				return terminals
			}
			if !result.Local && !result.LocalDone {
				if _, dup := terminals[result.Path]; dup {
					t.Errorf("second terminal result for %s", result.Path)
				}
				terminals[result.Path] = result
			}
			if onResult != nil {
				onResult(result)
			}
		case <-deadline:
			t.Fatal("discovery did not finish")
		}
	}
}

func waitForState(t *testing.T, c *OperationCoordinator, key string, ready func(*operationState) bool) {
	t.Helper()
	deadline := time.Now().Add(familyTestTimeout)
	for {
		c.mu.Lock()
		s := c.states[key]
		ok := s != nil && ready(s)
		c.mu.Unlock()
		if ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("coordinator did not reach the expected state")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestDiscoverFetchesOncePerFamily(t *testing.T) {
	for name, coordinator := range map[string]*OperationCoordinator{
		"coordinator":    NewOperationCoordinator(),
		"no coordinator": nil,
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			paths := append(makeCheckouts(t, root, "single", 5), makeCheckouts(t, root, "family", 40)...)
			const keys = 5 + 1
			g := newFamilyTestGit(root)

			terminals := collectTerminals(t, Discover(context.Background(), DiscoveryOptions{
				RootDir: root, Git: g, Fetch: true, Coordinator: coordinator,
			}), nil)

			if len(g.fetched) != keys || g.remoteDefaultCalls != keys {
				t.Errorf("fetches = %d, remote default queries = %d; want %d each", len(g.fetched), g.remoteDefaultCalls, keys)
			}
			if len(terminals) != len(paths) {
				t.Errorf("terminal results = %d, want %d", len(terminals), len(paths))
			}
			for _, path := range paths {
				result, ok := terminals[path]
				if !ok || result.Skipped || result.FetchErr != nil || result.Repo.Path != path || result.CoordinatorKey != g.key(path) {
					t.Errorf("%s: result = %#v (present %v), want its own successful result", path, result, ok)
				}
				if g.refreshed[path] != 1 {
					t.Errorf("%s: RefreshStatus calls = %d, want 1", path, g.refreshed[path])
				}
			}
			if len(g.refreshedBefore) != 0 {
				t.Errorf("status read before the family fetch ended: %v", g.refreshedBefore)
			}
		})
	}
}

func TestDiscoverFamilyFetchErrorReachesEveryMember(t *testing.T) {
	root := t.TempDir()
	paths := makeCheckouts(t, root, "family", 6)
	offline := errors.New("offline")
	g := newFamilyTestGit(root)
	g.fetchFn = func(context.Context, string) error { return offline }

	terminals := collectTerminals(t, Discover(context.Background(), DiscoveryOptions{
		RootDir: root, Git: g, Fetch: true, Coordinator: NewOperationCoordinator(),
	}), nil)

	for _, path := range paths {
		if err := terminals[path].FetchErr; !errors.Is(err, offline) {
			t.Errorf("%s: FetchErr = %v, want %v", path, err, offline)
		}
		if g.refreshed[path] != 1 {
			t.Errorf("%s: RefreshStatus calls = %d, want 1", path, g.refreshed[path])
		}
	}
	if len(g.fetched) != 1 || g.remoteDefaultCalls != 0 {
		t.Errorf("fetches = %d, remote default queries = %d; want 1 and 0", len(g.fetched), g.remoteDefaultCalls)
	}
}

func TestDiscoverAppliesRemoteDefaultBranchToFamily(t *testing.T) {
	root := t.TempDir()
	paths := makeCheckouts(t, root, "family", 6)
	g := newFamilyTestGit(root)
	g.remoteDefault = "develop"

	terminals := collectTerminals(t, Discover(context.Background(), DiscoveryOptions{
		RootDir: root, Git: g, Fetch: true, Coordinator: NewOperationCoordinator(),
	}), nil)

	for _, path := range paths {
		repo := terminals[path].Repo
		if repo.DefaultBranch != "develop" || repo.Status != StatusNonDefault || repo.DefaultBranchCheckedAt.IsZero() {
			t.Errorf("%s: repo = %#v, want confirmed default develop and non-default status", path, repo)
		}
	}
	if g.remoteDefaultCalls != 1 {
		t.Errorf("remote default queries = %d, want 1", g.remoteDefaultCalls)
	}
}

func TestFamilyLeaderDecidesDefaultBranchQuery(t *testing.T) {
	fresh := time.Now().Add(-time.Hour)
	stale := time.Now().Add(-remoteDefaultBranchTTL - time.Hour)
	member := func(path, defaultBranch string, checkedAt time.Time) RepoInfo {
		return RepoInfo{Path: path, CommonGitDir: "/family", Branch: "main", DefaultBranch: defaultBranch, DefaultBranchCheckedAt: checkedAt}
	}
	tests := []struct {
		name            string
		leader, sibling RepoInfo
		remoteErr       error
		wantQueries     int
		wantBranch      string
		wantCheckedAt   time.Time // zero means "just now"
	}{
		{"fresh leader vouches for unconfirmed sibling", member("/a", "trunk", fresh), member("/b", "main", time.Time{}), nil, 0, "trunk", fresh},
		{"fresh leader keeps sibling's newer confirmation", member("/a", "trunk", fresh), member("/b", "next", fresh.Add(time.Minute)), nil, 0, "next", fresh.Add(time.Minute)},
		{"stale leader updates fresh sibling", member("/a", "main", stale), member("/b", "main", fresh), nil, 1, "develop", time.Time{}},
		{"remote without HEAD", member("/a", "main", stale), member("/b", "main", stale), ErrNoRemoteHEAD, 1, "main", time.Time{}},
		{"failed query", member("/a", "main", stale), member("/b", "main", stale), errors.New("offline"), 1, "main", stale},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := &discoveryTestGit{remoteDefault: "develop", remoteDefaultErr: tt.remoteErr}
			start := time.Now()
			outcome := fetchFamily(context.Background(), checkout{repo: tt.leader, remote: "origin"}, g, nil, newHostHealth(), &defaultBranchConfirmation{}, nil)
			got := refreshMember(context.Background(), tt.sibling, g, outcome, nil)
			if g.remoteDefaultCalls != tt.wantQueries {
				t.Errorf("queries = %d, want %d", g.remoteDefaultCalls, tt.wantQueries)
			}
			if got.FetchErr != nil || got.Repo.DefaultBranch != tt.wantBranch {
				t.Errorf("default branch = %q, FetchErr = %v; want %q and nil", got.Repo.DefaultBranch, got.FetchErr, tt.wantBranch)
			}
			checkedAt := got.Repo.DefaultBranchCheckedAt
			if tt.wantCheckedAt.IsZero() && checkedAt.Before(start) || !tt.wantCheckedAt.IsZero() && !checkedAt.Equal(tt.wantCheckedAt) {
				t.Errorf("checked at %v, want %v (zero: just now)", checkedAt, tt.wantCheckedAt)
			}
			if want := computeStatus(got.Repo); got.Repo.Status != want {
				t.Errorf("status = %v, want %v", got.Repo.Status, want)
			}
		})
	}
}

func TestDiscoverFetchesOncePerRemoteOfFamily(t *testing.T) {
	root := t.TempDir()
	paths := makeCheckouts(t, root, "family", 12)
	g := newFamilyTestGit(root)
	g.remoteDefault = "develop"
	g.upstreams = make(map[string]string)
	for i, path := range paths {
		// Every third checkout has no upstream and belongs with origin.
		g.upstreams[path] = []string{"origin/feature", "fork/main", ""}[i%3]
	}
	forkErr := errors.New("fork offline")
	g.fetchFn = func(_ context.Context, path string) error {
		if g.upstreams[path] == "fork/main" {
			return forkErr
		}
		return nil
	}

	terminals := collectTerminals(t, Discover(context.Background(), DiscoveryOptions{
		RootDir: root, Git: g, Fetch: true, Coordinator: NewOperationCoordinator(),
	}), nil)

	remotes := make(map[string]int)
	for i, path := range g.fetched {
		remote := g.fetchedRemotes[i]
		remotes[remote]++
		if want := (RepoInfo{Upstream: g.upstreams[path]}).fetchRemote(); remote != want {
			t.Errorf("%s (upstream %q): fetched %q, want %q", path, g.upstreams[path], remote, want)
		}
	}
	if len(g.fetched) != 2 || remotes["origin"] != 1 || remotes["fork"] != 1 {
		t.Errorf("fetches by remote = %v, want one each for origin and fork", remotes)
	}
	if len(g.refreshedBefore) != 0 {
		t.Errorf("status read before the remote's fetch ended: %v", g.refreshedBefore)
	}
	for _, path := range paths {
		result, ok := terminals[path]
		if !ok || g.refreshed[path] != 1 || result.CoordinatorKey != g.familyKey {
			t.Errorf("%s: result = %#v (present %v) after %d status reads", path, result, ok, g.refreshed[path])
		}
		if fork := g.upstreams[path] == "fork/main"; errors.Is(result.FetchErr, forkErr) != fork || !fork && result.FetchErr != nil {
			t.Errorf("%s (upstream %q): FetchErr = %v, want only its own remote's error", path, g.upstreams[path], result.FetchErr)
		}
	}
}

func TestDiscoverQueriesDefaultBranchOnceAcrossRemotes(t *testing.T) {
	root := t.TempDir()
	paths := makeCheckouts(t, root, "family", 6)
	g := newFamilyTestGit(root)
	g.remoteDefault = "develop"
	g.upstreams = make(map[string]string)
	for i, path := range paths {
		g.upstreams[path] = []string{"origin/main", "fork/main", "main"}[i%3]
	}

	terminals := collectTerminals(t, Discover(context.Background(), DiscoveryOptions{
		RootDir: root, Git: g, Fetch: true, Coordinator: NewOperationCoordinator(),
	}), nil)

	if len(g.fetched) != 3 || g.remoteDefaultCalls != 1 {
		t.Errorf("fetches = %d, remote default queries = %d; want 3 and 1", len(g.fetched), g.remoteDefaultCalls)
	}
	for _, path := range paths {
		if got := terminals[path].Repo.DefaultBranch; got != "develop" {
			t.Errorf("%s: default branch = %q, want develop", path, got)
		}
	}
}

func TestParseStatusInfoUpstream(t *testing.T) {
	tests := []struct {
		name, header         string
		wantUpstream, remote string
	}{
		{"remote branch", "# branch.upstream fork/feature/x\n# branch.ab +1 -2\n", "fork/feature/x", "fork"},
		{"origin", "# branch.upstream origin/main\n# branch.ab +1 -2\n", "origin/main", "origin"},
		{"absent", "", "", "origin"},
		{"local branch", "# branch.upstream main\n# branch.ab +1 -2\n", "main", "."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseStatusInfo("# branch.oid abc\n# branch.head topic\n" + tt.header + "? new.txt")
			if got.branch != "topic" || got.changes != 1 || got.upstream != tt.wantUpstream {
				t.Errorf("parsed = %+v, want branch topic, 1 change, upstream %q", got, tt.wantUpstream)
			}
			if remote := (RepoInfo{Upstream: got.upstream}).fetchRemote(); remote != tt.remote {
				t.Errorf("remote = %q, want %q", remote, tt.remote)
			}
		})
	}
}

func TestDiscoverLateFamilyMemberReusesFetch(t *testing.T) {
	root := t.TempDir()
	early := makeCheckouts(t, root, "family", 1)[0]
	late := makeCheckouts(t, root, "family-late", 1)[0]
	release := make(chan struct{})
	g := newFamilyTestGit(root)
	g.remoteDefault = "develop"
	g.infoHook = func(path string) {
		if path == late {
			<-release
		}
	}

	terminals := collectTerminals(t, Discover(context.Background(), DiscoveryOptions{
		RootDir: root, Git: g, Fetch: true, Coordinator: NewOperationCoordinator(),
	}), func(result DiscoveryResult) {
		if result.Path == early && !result.Local {
			close(release)
		}
	})

	if len(g.fetched) != 1 || g.remoteDefaultCalls != 1 {
		t.Errorf("fetches = %v, remote default queries = %d; want one each", g.fetched, g.remoteDefaultCalls)
	}
	if got := terminals[late]; got.Skipped || got.Repo.DefaultBranch != "develop" || g.refreshed[late] != 1 {
		t.Errorf("late result = %#v after %d status reads, want the family's outcome after 1", got, g.refreshed[late])
	}
}

// The family's fetch blocks until an unrelated repository has been fetched, which
// can only happen if the waiting members leave fetch workers free.
func TestDiscoverWaitingFamilyDoesNotOccupyWorkers(t *testing.T) {
	root := t.TempDir()
	const members = 3 * fetchWorkers
	makeCheckouts(t, root, "family", members)
	single := makeCheckouts(t, root, "single", 1)[0]
	familyKnown := make(chan struct{})
	singleFetched := make(chan struct{})
	g := newFamilyTestGit(root)
	g.infoHook = func(path string) {
		if path == single {
			<-familyKnown
		}
	}
	g.fetchFn = func(ctx context.Context, path string) error {
		if path == single {
			close(singleFetched)
			return nil
		}
		select {
		case <-singleFetched:
			return nil
		case <-time.After(familyTestTimeout / 2):
			return errors.New("unrelated repository was starved")
		}
	}

	locals := 0
	terminals := collectTerminals(t, Discover(context.Background(), DiscoveryOptions{
		RootDir: root, Git: g, Fetch: true, Coordinator: NewOperationCoordinator(),
	}), func(result DiscoveryResult) {
		if result.Local {
			if locals++; locals == members {
				close(familyKnown)
			}
		}
	})
	if len(terminals) != members+1 {
		t.Errorf("terminal results = %d, want %d", len(terminals), members+1)
	}
	for path, result := range terminals {
		if result.FetchErr != nil {
			t.Errorf("%s: %v", path, result.FetchErr)
		}
	}
}

func TestDiscoverSupersededFamilyIsSkipped(t *testing.T) {
	root := t.TempDir()
	paths := makeCheckouts(t, root, "family", 6)
	g := newFamilyTestGit(root)
	c := NewOperationCoordinator()
	_, _, release, err := c.Acquire(context.Background(), g.familyKey, true)
	if err != nil {
		t.Fatal(err)
	}
	userDone := make(chan struct{})

	terminals := collectTerminals(t, Discover(context.Background(), DiscoveryOptions{
		RootDir: root, Git: g, Fetch: true, Coordinator: c,
	}), func(result DiscoveryResult) {
		if !result.LocalDone {
			return
		}
		// Every member has been handed over; supersede the queued family fetch.
		waitForState(t, c, g.familyKey, func(s *operationState) bool { return s.lowWaiting > 0 })
		go func() {
			defer close(userDone)
			_, _, _ = c.Run(context.Background(), g.familyKey, true, func(context.Context) error { return nil })
		}()
		waitForState(t, c, g.familyKey, func(s *operationState) bool { return s.highWaiting > 0 })
		release()
	})
	<-userDone

	for _, path := range paths {
		if got, ok := terminals[path]; !ok || !got.Skipped || got.Revision == 0 || got.CoordinatorKey != g.familyKey || !got.Repo.LastFetchedAt.IsZero() {
			t.Errorf("%s: result = %#v (present %v), want skipped with revision and key, without a fetch record", path, got, ok)
		}
	}
	if len(g.fetched) != 0 || len(g.refreshed) != 0 {
		t.Errorf("fetches = %v, status reads = %v; want none", g.fetched, g.refreshed)
	}
}

func TestDispatchRefreshesRetriesAfterSkippedFamily(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), familyTestTimeout)
	defer cancel()
	input := make(chan checkout)
	fetched := make(chan familyFetched)
	jobs := make(chan refreshJob)
	go dispatchRefreshes(ctx, input, fetched, jobs, nil, nil)
	member := func(path string) checkout {
		return checkout{repo: RepoInfo{Path: path, CommonGitDir: "/family"}, remote: "origin"}
	}

	input <- member("/a")
	if job := <-jobs; job.repo.Path != "/a" || job.outcome != nil {
		t.Fatalf("first job = %#v, want /a leading", job)
	}
	input <- member("/b")
	fetched <- familyFetched{leader: member("/a"), outcome: &familyOutcome{skipped: true}}
	if job := <-jobs; job.repo.Path != "/b" || job.outcome == nil || !job.outcome.skipped {
		t.Fatalf("waiting job = %#v, want /b with the skipped outcome", job)
	}
	input <- member("/c")
	if job := <-jobs; job.repo.Path != "/c" || job.outcome != nil {
		t.Fatalf("later job = %#v, want /c leading a new attempt", job)
	}
	close(input)
	fetched <- familyFetched{leader: member("/c"), outcome: &familyOutcome{}}
	if job, ok := <-jobs; ok {
		t.Fatalf("unexpected job %#v", job)
	}
}

func TestDiscoverCancelDuringFamilyFetch(t *testing.T) {
	root := t.TempDir()
	makeCheckouts(t, root, "family", 2*fetchWorkers)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	g := newFamilyTestGit(root)
	g.fetchFn = func(ctx context.Context, _ string) error {
		cancel()
		<-ctx.Done()
		return ctx.Err()
	}

	// Discover closes the channel only after all of its goroutines have returned.
	collectTerminals(t, Discover(ctx, DiscoveryOptions{
		RootDir: root, Git: g, Fetch: true, Coordinator: NewOperationCoordinator(),
	}), nil)
	if len(g.fetched) != 1 {
		t.Errorf("fetches = %v, want one", g.fetched)
	}
}
