package git

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

// cachedFetches gives each path a cached row that records a fetch of remote at.
func cachedFetches(remote string, at time.Time, paths ...string) map[string]RepoInfo {
	cached := make(map[string]RepoInfo, len(paths))
	for _, path := range paths {
		cached[path] = RepoInfo{Path: path, LastFetchedAt: at, LastFetchedRemote: remote}
	}
	return cached
}

func discoverCached(t *testing.T, root string, g Git, cached map[string]RepoInfo) map[string]DiscoveryResult {
	t.Helper()
	return collectTerminals(t, Discover(context.Background(), DiscoveryOptions{
		RootDir: root, Git: g, Fetch: true, Coordinator: NewOperationCoordinator(), CachedRepos: cached,
	}), nil)
}

func TestRecentlyFetched(t *testing.T) {
	now := time.Now()
	record := func(remote string, age time.Duration) RepoInfo {
		return RepoInfo{Upstream: "origin/main", LastFetchedRemote: remote, LastFetchedAt: now.Add(-age)}
	}
	onFork := record("origin", time.Minute)
	onFork.Upstream = "fork/main"
	unreadable := record("origin", time.Minute)
	unreadable.Upstream, unreadable.Error = "", errors.New("broken index")
	tests := []struct {
		name   string
		leader RepoInfo
		want   bool
	}{
		{"just fetched", record("origin", 0), true},
		{"inside the window", record("origin", recentFetchWindow-time.Nanosecond), true},
		{"window elapsed", record("origin", recentFetchWindow), false},
		{"future", record("origin", -time.Nanosecond), false},
		{"other remote", onFork, false},
		{"unreadable checkout", unreadable, false},
		{"no record", RepoInfo{Upstream: "origin/main"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := recentlyFetched(checkout{repo: tt.leader, remote: tt.leader.fetchRemote()}, now); got != tt.want {
				t.Errorf("recentlyFetched = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestDiscoverSkipsRecentFetch(t *testing.T) {
	root := t.TempDir()
	paths := append(makeCheckouts(t, root, "single", 3), makeCheckouts(t, root, "family", 2*fetchWorkers)...)
	at := time.Now().Add(-time.Minute)
	g := newFamilyTestGit(root)

	terminals := discoverCached(t, root, g, cachedFetches("origin", at, paths...))

	if len(g.fetched) != 0 || g.remoteDefaultCalls != 0 || len(g.refreshed) != 0 {
		t.Errorf("fetches = %v, default branch queries = %d, status rereads = %v; want none", g.fetched, g.remoteDefaultCalls, g.refreshed)
	}
	if len(terminals) != len(paths) {
		t.Errorf("terminal results = %d, want %d", len(terminals), len(paths))
	}
	for _, path := range paths {
		got := terminals[path]
		if got.Skipped || got.FetchErr != nil || got.Repo.Path != path || got.Repo.Status != StatusUpToDate || got.CoordinatorKey != g.key(path) {
			t.Errorf("%s: result = %#v, want its own successful result", path, got)
		}
		if !got.Repo.LastFetchedAt.Equal(at) || got.Repo.LastFetchedRemote != "origin" {
			t.Errorf("%s: record = %v %q, want it unchanged", path, got.Repo.LastFetchedAt, got.Repo.LastFetchedRemote)
		}
	}
}

func TestDiscoverFetchesWithoutUsableRecord(t *testing.T) {
	tests := []struct {
		name     string
		remote   string        // recorded
		age      time.Duration // recorded
		upstream string
		want     string // remote recorded afterwards
	}{
		{"expired", "origin", recentFetchWindow + time.Minute, "origin/main", "origin"},
		{"future", "origin", -time.Hour, "origin/main", "origin"},
		{"switched to another remote", "origin", time.Minute, "fork/main", "fork"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			paths := makeCheckouts(t, root, "family", 3)
			g := newFamilyTestGit(root)
			g.upstreams = make(map[string]string)
			for _, path := range paths {
				g.upstreams[path] = tt.upstream
			}
			start := time.Now()

			terminals := discoverCached(t, root, g, cachedFetches(tt.remote, start.Add(-tt.age), paths...))

			if len(g.fetched) != 1 {
				t.Errorf("fetches = %v, want one", g.fetched)
			}
			for _, path := range paths {
				repo := terminals[path].Repo
				if repo.LastFetchedAt.Before(start) || repo.LastFetchedAt.After(time.Now()) || repo.LastFetchedRemote != tt.want {
					t.Errorf("%s: record = %v %q, want this run's fetch of %s", path, repo.LastFetchedAt, repo.LastFetchedRemote, tt.want)
				}
			}
		})
	}
}

func TestDiscoverDoesNotRecordFailedFetch(t *testing.T) {
	root := t.TempDir()
	paths := makeCheckouts(t, root, "family", 3)
	g := newFamilyTestGit(root)
	g.fetchFn = func(context.Context, string) error { return errors.New("offline") }
	expired := time.Now().Add(-time.Hour)
	cached := cachedFetches("origin", expired, paths...)

	for run := 1; run <= 2; run++ {
		terminals := discoverCached(t, root, g, cached)
		if len(g.fetched) != run {
			t.Errorf("fetches after run %d = %d, want %d", run, len(g.fetched), run)
		}
		for path, result := range terminals {
			if result.FetchErr == nil || !result.Repo.LastFetchedAt.Equal(expired) {
				t.Errorf("%s: FetchErr = %v, record = %v; want an error and the old record", path, result.FetchErr, result.Repo.LastFetchedAt)
			}
			cached[path] = result.Repo
		}
	}
}

// The sibling is held until the leader's result is final, which fixes who leads.
func TestDiscoverRecentFetchIsDecidedByLeader(t *testing.T) {
	for _, leaderRecent := range []bool{true, false} {
		t.Run(fmt.Sprintf("leader recent %v", leaderRecent), func(t *testing.T) {
			root := t.TempDir()
			paths := makeCheckouts(t, root, "family", 2)
			leader, sibling := paths[0], paths[1]
			recent, wantFetches := leader, 0
			if !leaderRecent {
				recent, wantFetches = sibling, 1
			}
			cached := cachedFetches("origin", time.Now().Add(-time.Minute), recent)
			// The leader's confirmed default branch reaches its sibling either way.
			row := cached[leader]
			row.DefaultBranch, row.DefaultBranchCheckedAt = "develop", time.Now().Add(-time.Hour)
			cached[leader] = row
			release := make(chan struct{})
			g := newFamilyTestGit(root)
			g.infoHook = func(path string) {
				if path == sibling {
					<-release
				}
			}

			terminals := collectTerminals(t, Discover(context.Background(), DiscoveryOptions{
				RootDir: root, Git: g, Fetch: true, Coordinator: NewOperationCoordinator(), CachedRepos: cached,
			}), func(result DiscoveryResult) {
				if result.Path == leader && !result.Local {
					close(release)
				}
			})

			if len(g.fetched) != wantFetches || g.remoteDefaultCalls != 0 {
				t.Errorf("fetches = %v, default branch queries = %d; want %d and 0", g.fetched, g.remoteDefaultCalls, wantFetches)
			}
			for _, path := range paths {
				got, ok := terminals[path]
				if !ok || got.Skipped || got.FetchErr != nil || got.Repo.DefaultBranch != "develop" || got.Repo.Status != StatusNonDefault {
					t.Errorf("%s: result = %#v (present %v), want success with default branch develop", path, got, ok)
				}
			}
			if at := terminals[sibling].Repo.LastFetchedAt; leaderRecent && !at.IsZero() {
				t.Errorf("sibling record = %v, want none without a fetch", at)
			}
		})
	}
}

// A checkout whose first status read failed still gets its second one.
func TestDiscoverRereadsUnreadableMemberOfRecentFamily(t *testing.T) {
	root := t.TempDir()
	paths := makeCheckouts(t, root, "family", 2)
	leader, broken := paths[0], paths[1]
	release := make(chan struct{})
	g := newFamilyTestGit(root)
	g.statusErr = map[string]error{broken: errors.New("broken index")}
	g.infoHook = func(path string) {
		if path == broken {
			<-release
		}
	}

	terminals := collectTerminals(t, Discover(context.Background(), DiscoveryOptions{
		RootDir: root, Git: g, Fetch: true, CachedRepos: cachedFetches("origin", time.Now().Add(-time.Minute), paths...),
	}), func(result DiscoveryResult) {
		if result.Path == leader && !result.Local {
			close(release)
		}
	})

	if len(g.fetched) != 0 || g.refreshed[broken] != 1 || g.refreshed[leader] != 0 {
		t.Errorf("fetches = %v, status rereads = %v; want only %s reread", g.fetched, g.refreshed, broken)
	}
	if len(terminals) != 2 {
		t.Errorf("terminal results = %d, want 2", len(terminals))
	}
}

// Every fetch worker blocks until all recently fetched rows are final, so those
// must not need a worker; the remaining fetches must still all run afterwards.
func TestDiscoverRecentAndExpiredGroupsDoNotDelayEachOther(t *testing.T) {
	root := t.TempDir()
	const recentCount, expiredCount = 50, 2 * fetchWorkers
	recent := makeCheckouts(t, root, "recent", recentCount)
	makeCheckouts(t, root, "expired", expiredCount)
	recentDone := make(chan struct{})
	g := newFamilyTestGit(root)
	g.fetchFn = func(context.Context, string) error {
		select {
		case <-recentDone:
			return nil
		case <-time.After(familyTestTimeout / 2):
			return errors.New("recently fetched rows waited for a worker")
		}
	}
	cached := cachedFetches("origin", time.Now().Add(-time.Minute), recent...)

	seen := 0
	terminals := collectTerminals(t, Discover(context.Background(), DiscoveryOptions{
		RootDir: root, Git: g, Fetch: true, Coordinator: NewOperationCoordinator(), CachedRepos: cached,
	}), func(result DiscoveryResult) {
		if _, ok := cached[result.Path]; ok && !result.Local {
			if seen++; seen == recentCount {
				close(recentDone)
			}
		}
	})

	if len(g.fetched) != expiredCount || len(terminals) != recentCount+expiredCount {
		t.Errorf("fetches = %d, terminal results = %d; want %d and %d", len(g.fetched), len(terminals), expiredCount, recentCount+expiredCount)
	}
	for path, result := range terminals {
		if result.FetchErr != nil {
			t.Errorf("%s: %v", path, result.FetchErr)
		}
	}
}

func TestDiscoverReusesFetchRecordFromSavedCache(t *testing.T) {
	old := CacheDir
	CacheDir = t.TempDir()
	t.Cleanup(func() { CacheDir = old })
	root := t.TempDir()
	paths := append(makeCheckouts(t, root, "single", 2), makeCheckouts(t, root, "family", 4)...)
	g := newFamilyTestGit(root)

	first := discoverCached(t, root, g, nil)
	if len(g.fetched) != 3 {
		t.Fatalf("first run fetches = %v, want 3", g.fetched)
	}
	var rows []RepoInfo
	for _, result := range first {
		rows = append(rows, result.Repo)
	}
	SaveDiscoveryCache(root, false, NextDiscoveryCacheSeq(), rows)
	cached := make(map[string]RepoInfo)
	for _, repo := range LoadDiscoveryCache(root, false) {
		cached[repo.Path] = repo
	}

	locals := 0
	second := collectTerminals(t, Discover(context.Background(), DiscoveryOptions{
		RootDir: root, Git: g, Fetch: true, Coordinator: NewOperationCoordinator(), CachedRepos: cached,
	}), func(result DiscoveryResult) {
		if result.Local {
			locals++
			// The local snapshot is saved too, so it must carry the record.
			if want := first[result.Path].Repo; !result.Repo.LastFetchedAt.Equal(want.LastFetchedAt) || result.Repo.LastFetchedRemote != "origin" {
				t.Errorf("%s: local record = %v %q, want %v", result.Path, result.Repo.LastFetchedAt, result.Repo.LastFetchedRemote, want.LastFetchedAt)
			}
		}
	})

	if len(g.fetched) != 3 {
		t.Errorf("fetches after second run = %v, want no new ones", g.fetched)
	}
	if locals != len(paths) || len(second) != len(paths) {
		t.Errorf("local results = %d, terminal results = %d; want %d each", locals, len(second), len(paths))
	}
	for _, path := range paths {
		if at := first[path].Repo.LastFetchedAt; at.IsZero() || !second[path].Repo.LastFetchedAt.Equal(at) {
			t.Errorf("%s: record = %v after %v, want it set and unchanged", path, second[path].Repo.LastFetchedAt, at)
		}
	}
}
