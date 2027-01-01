package git

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yachiko/fossor/internal/gittest"
)

func noRemotes(_, remote string) (string, error) {
	return "", fmt.Errorf("%w: %s", ErrNoSuchRemote, remote)
}

func TestDiscoverCompletesRepositoriesWithoutRemote(t *testing.T) {
	root := t.TempDir()
	paths := append(makeCheckouts(t, root, "single", 3), makeCheckouts(t, root, "family", 5)...)
	broken := makeCheckouts(t, root, "broken", 1)[0]
	g := newFamilyTestGit(root)
	g.remoteURL = noRemotes
	g.statusErr = map[string]error{broken: errors.New("broken index")}

	terminals := discoverCached(t, root, g, nil)

	if len(g.fetched) != 0 || g.remoteDefaultCalls != 0 {
		t.Errorf("fetches = %v, default branch queries = %d; want none", g.fetched, g.remoteDefaultCalls)
	}
	for _, path := range append(paths, broken) {
		got, ok := terminals[path]
		if !ok || got.Skipped || got.FetchErr != nil || got.Repo.Path != path || got.Revision == 0 {
			t.Errorf("%s: result = %#v (present %v), want success", path, got, ok)
		}
		if !got.Repo.LastFetchedAt.IsZero() || got.Repo.LastFetchedRemote != "" {
			t.Errorf("%s: record = %v %q, want none", path, got.Repo.LastFetchedAt, got.Repo.LastFetchedRemote)
		}
	}
	// Nothing was fetched, so only the failed first read is repeated.
	if len(g.refreshed) != 1 || g.refreshed[broken] != 1 {
		t.Errorf("status rereads = %v, want only %s", g.refreshed, broken)
	}
}

func TestDiscoverWithoutOriginSkipsOnlyDefaultBranchQuery(t *testing.T) {
	root := t.TempDir()
	path := makeCheckouts(t, root, "single", 1)[0]
	g := newFamilyTestGit(root)
	g.upstreams = map[string]string{path: "fork/main"}
	g.remoteURL = func(path, remote string) (string, error) {
		if remote == "origin" {
			return noRemotes(path, remote)
		}
		return "https://fork.example/repo", nil
	}
	got := discoverCached(t, root, g, nil)[path]
	if len(g.fetched) != 1 || g.fetchedRemotes[0] != "fork" || g.remoteDefaultCalls != 0 {
		t.Errorf("fetched %v from %v, default branch queries = %d; want fork once and no query", g.fetched, g.fetchedRemotes, g.remoteDefaultCalls)
	}
	if got.FetchErr != nil || got.Repo.LastFetchedRemote != "fork" {
		t.Errorf("result = %#v, want a recorded fetch of fork", got)
	}
}

func TestDiscoverRepositoryWithoutRemotesRealGit(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "repo")
	gittest.Run(t, root, "init", path)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	got, ok := collectTerminals(t, Discover(ctx, DiscoveryOptions{
		RootDir: root, Git: NewExecGit(), Fetch: true, Coordinator: NewOperationCoordinator(),
	}), nil)[path]
	if !ok || got.FetchErr != nil || got.Repo.Error != nil || !got.Repo.LastFetchedAt.IsZero() {
		t.Errorf("result = %#v (present %v), want success without a fetch record", got, ok)
	}
}

const testRemoteTimeout = 20 * time.Millisecond

// hostTestGit gives every checkout a remote on the host named by the first part
// of its directory name: "dead-03" is on dead.example, "local-00" on a path.
func hostTestGit(root string) *familyTestGit {
	g := newFamilyTestGit(root)
	g.remoteURL = func(path, _ string) (string, error) {
		name, _, _ := strings.Cut(filepath.Base(path), "-")
		if name == "local" {
			return "/srv/" + filepath.Base(path), nil
		}
		return "https://user:secret@" + name + ".example/" + filepath.Base(path), nil
	}
	return g
}

func timeOut(ctx context.Context) error {
	<-ctx.Done()
	return fmt.Errorf("git fetch timed out: %w", ctx.Err())
}

// discoverOneAtATime scans checkouts of root while blocked fetches occupy all
// fetch workers but one, so that the remaining fetches run one after another.
// It returns their results only.
func discoverOneAtATime(t *testing.T, root string, g *familyTestGit, checkouts int) map[string]DiscoveryResult {
	t.Helper()
	blockers := make(map[string]bool)
	for _, path := range makeCheckouts(t, root, "blocker", fetchWorkers-1) {
		blockers[path] = true
	}
	occupied, release := make(chan struct{}), make(chan struct{})
	g.infoHook = func(path string) {
		if !blockers[path] {
			<-occupied
		}
	}
	var started atomic.Int32
	fetchFn := g.fetchFn
	g.fetchFn = func(ctx context.Context, path string) error {
		if !blockers[path] {
			return fetchFn(ctx, path)
		}
		if int(started.Add(1)) == len(blockers) {
			close(occupied)
		}
		<-release // deliberately beyond its limit: the worker stays busy
		return nil
	}
	done := 0
	terminals := collectTerminals(t, Discover(context.Background(), DiscoveryOptions{
		RootDir: root, Git: g, Fetch: true, Coordinator: NewOperationCoordinator(),
	}), func(result DiscoveryResult) {
		if !result.Local && !result.LocalDone && !blockers[result.Path] {
			if done++; done == checkouts {
				close(release)
			}
		}
	})
	for path := range blockers {
		if err := terminals[path].FetchErr; err != nil {
			t.Errorf("%s: %v", path, err)
		}
		delete(terminals, path)
	}
	return terminals
}

func countFetched(g *familyTestGit, prefix string) int {
	n := 0
	for _, path := range g.fetched {
		if strings.HasPrefix(filepath.Base(path), prefix) {
			n++
		}
	}
	return n
}

func TestDiscoverSkipsHostAfterTwoTimeouts(t *testing.T) {
	shortenRemoteTimeouts(t, testRemoteTimeout)
	root := t.TempDir()
	// The family sorts last, so it is skipped as a whole.
	const singles, members = 20, 5
	paths := append(makeCheckouts(t, root, "dead", singles), makeCheckouts(t, root, "family", members)...)
	g := hostTestGit(root)
	byName := g.remoteURL
	g.remoteURL = func(path, remote string) (string, error) {
		if strings.HasPrefix(filepath.Base(path), "family-") {
			return "git@DEAD.example:family.git", nil
		}
		return byName(path, remote)
	}
	g.fetchFn = func(ctx context.Context, _ string) error { return timeOut(ctx) }
	terminals := discoverOneAtATime(t, root, g, len(paths))

	if got := len(g.fetched) - (fetchWorkers - 1); got != 2 {
		t.Errorf("fetches attempted on the dead host = %d, want 2", got)
	}
	// The leader of a family that timed out instead shares that with its members.
	timedOut := 0
	for _, path := range paths {
		result, ok := terminals[path]
		if !ok || result.Skipped || result.FetchErr == nil || result.Repo.Path != path {
			t.Errorf("%s: result = %#v (present %v), want a remote error", path, result, ok)
			continue
		}
		if !result.Repo.LastFetchedAt.IsZero() || result.Repo.DefaultBranch != "main" {
			t.Errorf("%s: repo = %#v, want no fetch record and the known default branch", path, result.Repo)
		}
		switch result.FetchErr.Error() {
		case "host dead.example did not respond, fetch skipped (press f to retry)":
		case "fetch from origin timed out after " + testRemoteTimeout.String():
			timedOut++
		default:
			t.Errorf("%s: unexpected error %q", path, result.FetchErr)
		}
	}
	if timedOut < 2 || timedOut > 1+members {
		t.Errorf("rows that timed out = %d, want those of two fetches", timedOut)
	}
}

func TestDiscoverDeadHostDoesNotHoldUpOthers(t *testing.T) {
	shortenRemoteTimeouts(t, testRemoteTimeout)
	root := t.TempDir()
	dead := makeCheckouts(t, root, "dead", 5*fetchWorkers)
	live := makeCheckouts(t, root, "live", 2*fetchWorkers)
	g := hostTestGit(root)
	g.fetchFn = func(ctx context.Context, path string) error {
		if strings.HasPrefix(filepath.Base(path), "dead-") {
			return timeOut(ctx)
		}
		return nil
	}

	terminals := discoverCached(t, root, g, nil)

	// Every worker may be on its first fetch, and the one that times out first may
	// start another before the second timeout: one round of waiting, not five.
	if got := countFetched(g, "dead-"); got < 2 || got > fetchWorkers+1 {
		t.Errorf("fetches attempted on the dead host = %d, want 2 to %d", got, fetchWorkers+1)
	}
	if got := countFetched(g, "live-"); got != len(live) {
		t.Errorf("fetches on the live host = %d, want %d", got, len(live))
	}
	for _, path := range dead {
		if terminals[path].FetchErr == nil {
			t.Errorf("%s: no error", path)
		}
	}
	for _, path := range live {
		if got, ok := terminals[path]; !ok || got.FetchErr != nil || got.Repo.LastFetchedAt.IsZero() {
			t.Errorf("%s: result = %#v (present %v), want a recorded fetch", path, got, ok)
		}
	}
}

func TestDiscoverKeepsContactingHost(t *testing.T) {
	denied := errors.New("Permission denied (publickey)")
	tests := []struct {
		name, prefix string
		fetch        func(ctx context.Context, attempt int) error
	}{
		{"fast failures", "denied", func(context.Context, int) error { return denied }},
		{"success after each timeout", "flaky", func(ctx context.Context, attempt int) error {
			if attempt%2 == 0 {
				return nil
			}
			return timeOut(ctx)
		}},
		{"local remotes", "local", func(ctx context.Context, _ int) error { return timeOut(ctx) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			shortenRemoteTimeouts(t, testRemoteTimeout)
			root := t.TempDir()
			paths := makeCheckouts(t, root, tt.prefix, 8)
			g := hostTestGit(root)
			var attempts atomic.Int32
			g.fetchFn = func(ctx context.Context, _ string) error { return tt.fetch(ctx, int(attempts.Add(1))) }

			terminals := discoverOneAtATime(t, root, g, len(paths))

			if int(attempts.Load()) != len(paths) || len(terminals) != len(paths) {
				t.Errorf("attempts = %d, results = %d; want %d each", attempts.Load(), len(terminals), len(paths))
			}
			for path, result := range terminals {
				var skipped *unresponsiveHostError
				if errors.As(result.FetchErr, &skipped) {
					t.Errorf("%s was skipped: %v", path, result.FetchErr)
				}
			}
		})
	}
}

// The query asks origin, so a dead origin must not hold a worker for each
// repository that successfully fetched another remote.
func TestDiscoverSkipsDefaultBranchQueryToDeadOrigin(t *testing.T) {
	root := t.TempDir()
	path := makeCheckouts(t, root, "repo", 1)[0]
	g := newFamilyTestGit(root)
	g.remoteURL = func(_, remote string) (string, error) { return "https://" + remote + ".example/repo", nil }
	hosts := newHostHealth()
	for range unresponsiveAfter {
		hosts.observe("origin.example", context.DeadlineExceeded)
	}
	outcome := fetchFamily(context.Background(), checkout{repo: RepoInfo{Path: path}, remote: "fork"}, g, nil, hosts, &defaultBranchConfirmation{}, nil)
	if outcome.fetchErr != nil || outcome.fetchedAt.IsZero() || g.remoteDefaultCalls != 0 {
		t.Errorf("outcome = %+v, queries = %d; want fork fetched and no query", outcome, g.remoteDefaultCalls)
	}
}

func TestDiscoverCancelWithDeadHost(t *testing.T) {
	root := t.TempDir()
	makeCheckouts(t, root, "dead", 3*fetchWorkers)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	g := hostTestGit(root)
	var started atomic.Int32
	g.fetchFn = func(ctx context.Context, _ string) error {
		if started.Add(1) == fetchWorkers {
			cancel()
		}
		return timeOut(ctx)
	}
	before := runtime.NumGoroutine()
	// With the real 30-second limit, only cancellation can end this in time.
	collectTerminals(t, Discover(ctx, DiscoveryOptions{
		RootDir: root, Git: g, Fetch: true, Coordinator: NewOperationCoordinator(),
	}), nil)
	for deadline := time.Now().Add(familyTestTimeout); runtime.NumGoroutine() > before; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("goroutines = %d, want at most the %d from before", runtime.NumGoroutine(), before)
		}
	}
}

// configureRemotes makes the fake report remotes with the given names only.
func configureRemotes(g *familyTestGit, config RemoteConfig) {
	g.remoteConfig = config
	g.remoteURL = func(path, remote string) (string, error) {
		if !slices.Contains(config.Remotes, remote) {
			return noRemotes(path, remote)
		}
		return "https://" + strings.ReplaceAll(remote, "/", "-") + ".example/repo", nil
	}
}

// The record names the contacted remote, here the repository's only one, although
// the status output suggests origin. It must match exactly as long as that holds.
func TestDiscoverRecordsAndComparesResolvedRemote(t *testing.T) {
	tests := []struct {
		name     string
		config   RemoteConfig
		upstream string
		fetched  string
		changed  RemoteConfig // before the last run
		refetch  string       // remote fetched by the last run
	}{
		{"sole remote", RemoteConfig{Remotes: []string{"solo"}}, "", "solo",
			RemoteConfig{Remotes: []string{"origin", "solo"}}, "origin"},
		{"slash in remote name", RemoteConfig{Remotes: []string{"origin", "team/fork"}, BranchRemotes: map[string]string{"main": "team/fork"}}, "team/fork/main", "team/fork",
			RemoteConfig{Remotes: []string{"origin", "team/fork", "team/b"}, BranchRemotes: map[string]string{"main": "team/b"}}, "team/b"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			paths := makeCheckouts(t, root, "family", 4)
			g := newFamilyTestGit(root)
			g.upstreams = make(map[string]string)
			for _, path := range paths {
				g.upstreams[path] = tt.upstream
			}
			configureRemotes(g, tt.config)
			cached := make(map[string]RepoInfo)
			run := func(wantFetched []string, wantRecord string) {
				t.Helper()
				g.remoteConfigReads = 0
				terminals := discoverCached(t, root, g, cached)
				if !slices.Equal(g.fetchedRemotes, wantFetched) {
					t.Errorf("fetched remotes = %v, want %v", g.fetchedRemotes, wantFetched)
				}
				if g.remoteConfigReads != 1 {
					t.Errorf("config reads = %d, want 1 for the whole family", g.remoteConfigReads)
				}
				for _, path := range paths {
					got, ok := terminals[path]
					if !ok || got.FetchErr != nil || got.Repo.LastFetchedRemote != wantRecord {
						t.Errorf("%s: result = %#v (present %v), want a record of %s", path, got, ok, wantRecord)
					}
					cached[path] = got.Repo
				}
			}
			run([]string{tt.fetched}, tt.fetched)
			run([]string{tt.fetched}, tt.fetched) // recent: nothing new
			configureRemotes(g, tt.changed)
			run([]string{tt.fetched, tt.refetch}, tt.refetch)
		})
	}
}

// Members of a wrongly guessed family can belong to different remotes, one of
// which another family is already fetching.
func TestDispatchRefreshesRegroupsWrongGuess(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), familyTestTimeout)
	defer cancel()
	input := make(chan checkout)
	fetched := make(chan familyFetched)
	jobs := make(chan refreshJob)
	go dispatchRefreshes(ctx, input, fetched, jobs, nil, nil)
	member := func(branch, remote string, guessed bool) checkout {
		return checkout{repo: RepoInfo{Path: "/" + branch, Branch: branch, CommonGitDir: "/family"}, remote: remote, guessed: guessed}
	}
	config := &RemoteConfig{BranchRemotes: map[string]string{"a": "team/a", "b": "team/b", "c": "fork", "late": "team/a"}}

	fork := member("fork", "fork", false)
	input <- fork
	if job := <-jobs; job.remote != "fork" || job.outcome != nil {
		t.Fatalf("job = %#v, want fork fetched", job)
	}
	input <- member("a", "team", true)
	guess := <-jobs
	if guess.remote != "team" || !guess.guessed {
		t.Fatalf("job = %#v, want the guess looked up", guess)
	}
	input <- member("b", "team", true)
	input <- member("c", "team", true)
	fetched <- familyFetched{leader: guess.checkout, outcome: &familyOutcome{noFetch: true, noRemote: true}, config: config}
	for _, want := range []string{"team/a", "team/b"} {
		if job := <-jobs; job.remote != want || job.guessed || job.outcome != nil {
			t.Fatalf("job = %#v, want %s fetched", job, want)
		}
	}
	input <- member("late", "team", true)
	close(input)
	outcome := &familyOutcome{}
	fetched <- familyFetched{leader: fork, outcome: outcome}
	if job := <-jobs; job.repo.Branch != "c" || job.outcome != outcome {
		t.Fatalf("job = %#v, want c to share fork's fetch", job)
	}
	fetched <- familyFetched{leader: member("a", "team/a", false), outcome: outcome}
	if job := <-jobs; job.repo.Branch != "late" || job.outcome != outcome {
		t.Fatalf("job = %#v, want the late checkout to share team/a's fetch", job)
	}
	fetched <- familyFetched{leader: member("b", "team/b", false), outcome: outcome}
	if job, ok := <-jobs; ok {
		t.Fatalf("unexpected job %#v", job)
	}
}

// A leader whose remote is certain does not vouch for members that guessed it.
func TestDispatchRefreshesRegroupsGuessesBehindCertainLeader(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), familyTestTimeout)
	defer cancel()
	input := make(chan checkout)
	fetched := make(chan familyFetched)
	jobs := make(chan refreshJob)
	results := make(chan DiscoveryResult)
	go dispatchRefreshes(ctx, input, fetched, jobs, results, nil)
	leader := checkout{repo: RepoInfo{Path: "/a", Branch: "a", CommonGitDir: "/family"}, remote: "origin"}
	input <- leader
	<-jobs
	certain, guess := leader, leader
	certain.repo.Path = "/b"
	guess.repo.Path, guess.repo.Branch, guess.guessed = "/c", "c", true
	input <- certain
	input <- guess
	close(input)
	fetched <- familyFetched{leader: leader, outcome: &familyOutcome{noFetch: true, noRemote: true}, config: &RemoteConfig{BranchRemotes: map[string]string{"c": "fork"}}}
	if result := <-results; result.Path != "/b" {
		t.Errorf("result = %#v, want /b completed without a fetch", result)
	}
	job := <-jobs
	if job.repo.Path != "/c" || job.remote != "fork" || job.outcome != nil {
		t.Fatalf("job = %#v, want /c to fetch fork", job)
	}
	fetched <- familyFetched{leader: job.checkout, outcome: &familyOutcome{}}
	if job, ok := <-jobs; ok {
		t.Fatalf("unexpected job %#v", job)
	}
}

func TestDiscoverCountsTimeoutsOfResolvedRemote(t *testing.T) {
	shortenRemoteTimeouts(t, testRemoteTimeout)
	root := t.TempDir()
	paths := makeCheckouts(t, root, "single", 6)
	g := newFamilyTestGit(root)
	configureRemotes(g, RemoteConfig{Remotes: []string{"solo"}})
	g.fetchFn = func(ctx context.Context, _ string) error { return timeOut(ctx) }
	terminals := discoverOneAtATime(t, root, g, len(paths))
	skipped := 0
	for _, result := range terminals {
		var unresponsive *unresponsiveHostError
		if errors.As(result.FetchErr, &unresponsive) && unresponsive.host == "solo.example" {
			skipped++
		}
	}
	if skipped != len(paths)-2 {
		t.Errorf("skipped = %d, want all but two", skipped)
	}
}

// Only a guess that fails is worth a look at the configuration.
func TestDiscoverReadsConfigOnlyWhenNeeded(t *testing.T) {
	root := t.TempDir()
	g := newFamilyTestGit(root)
	g.upstreams = make(map[string]string)
	for _, path := range makeCheckouts(t, root, "single", 3) {
		g.upstreams[path] = "origin/feature/x"
	}
	discoverCached(t, root, g, nil)
	if g.remoteConfigReads != 0 || len(g.fetched) != 3 {
		t.Errorf("config reads = %d, fetches = %d; want 0 and 3", g.remoteConfigReads, len(g.fetched))
	}

	// With an unreadable configuration the guess stands.
	g = newFamilyTestGit(root)
	g.remoteConfigErr = errors.New("bad config line 3")
	discoverCached(t, root, g, nil)
	if !slices.Equal(g.fetchedRemotes, []string{"origin", "origin", "origin"}) {
		t.Errorf("fetched remotes = %v, want origin for each", g.fetchedRemotes)
	}
}
