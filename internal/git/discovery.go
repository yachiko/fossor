package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	localStatusWorkers = 8
	fetchWorkers       = 16
	// remoteDefaultBranchTTL bounds how often discovery spends a second network
	// round-trip confirming a default branch, which rarely changes.
	remoteDefaultBranchTTL = 24 * time.Hour
	// recentFetchWindow is how long a successful discovery fetch stands in for a
	// new one, so that restarting Fossor does not repeat all network work.
	recentFetchWindow = 5 * time.Minute
)

// DiscoveryResult carries a discovered repo or indicates completion.
type DiscoveryResult struct {
	Repo           RepoInfo
	FetchErr       error
	Path           string
	Skipped        bool
	Revision       uint64
	CoordinatorKey string
	Local          bool
	LocalDone      bool
}

// DiscoveryOptions configures discovery behavior.
type DiscoveryOptions struct {
	RootDir     string
	Recursive   bool
	Git         Git
	Fetch       bool
	Coordinator *OperationCoordinator
	CachedRepos map[string]RepoInfo
}

// Discover streams each local status before queuing its optional remote refresh.
// LocalDone marks the complete local snapshot; the channel closes only after all
// queued refreshes have produced a terminal result.
func Discover(ctx context.Context, opts DiscoveryOptions) <-chan DiscoveryResult {
	ch := make(chan DiscoveryResult, 32)

	go func() {
		defer close(ch)
		paths := make(chan string)
		var refreshInput chan RepoInfo
		refreshes := make(chan refreshJob)
		fetched := make(chan familyFetched)
		hosts := newHostHealth()
		var localWG, fetchWG, schedulerWG sync.WaitGroup

		for range localStatusWorkers {
			localWG.Add(1)
			go func() {
				defer localWG.Done()
				for path := range paths {
					info, err := opts.Git.GetRepoInfo(ctx, path)
					if err != nil {
						continue
					}
					if cached, ok := opts.CachedRepos[path]; ok {
						// The fetch record holds whatever the default branch or
						// this status read is, and each scan rewrites the cache.
						info.LastFetchedAt = cached.LastFetchedAt
						info.LastFetchedRemote = cached.LastFetchedRemote
						// computeStatus ignores Error, so an error row keeps its status.
						if cached.DefaultBranch != "" && info.Error == nil {
							info.DefaultBranch = cached.DefaultBranch
							info.DefaultBranchCheckedAt = cached.DefaultBranchCheckedAt
							info.Status = computeStatus(info)
						}
					}
					if !sendDiscovery(ctx, ch, DiscoveryResult{Repo: info, Path: path, Local: true}) {
						return
					}
					if opts.Fetch && !sendRepo(ctx, refreshInput, info) {
						return
					}
				}
			}()
		}

		if opts.Fetch {
			refreshInput = make(chan RepoInfo)
			for range fetchWorkers {
				fetchWG.Add(1)
				go func() {
					defer fetchWG.Done()
					for job := range refreshes {
						outcome := job.outcome
						if outcome == nil {
							outcome = fetchFamily(ctx, job.repo, opts.Git, opts.Coordinator, hosts, job.confirmation)
							select {
							case fetched <- familyFetched{key: familyKeyOf(job.repo), outcome: outcome}:
							case <-ctx.Done():
								return
							}
						}
						result := refreshMember(ctx, job.repo, opts.Git, outcome)
						if !sendDiscovery(ctx, ch, result) {
							return
						}
					}
				}()
			}
			schedulerWG.Add(1)
			go func() {
				defer schedulerWG.Done()
				dispatchRefreshes(ctx, refreshInput, fetched, refreshes, ch)
			}()
		}

		// Candidates stream to status workers as the walk finds them; the
		// workers' first Git call rejects submodules and invalid directories.
		if !findRepos(ctx, opts.RootDir, opts.Recursive, func(path string) bool {
			return sendPath(ctx, paths, path)
		}) {
			close(paths)
			localWG.Wait()
			if opts.Fetch {
				close(refreshInput)
				schedulerWG.Wait()
				fetchWG.Wait()
			}
			return
		}
		close(paths)
		localWG.Wait()
		if !sendDiscovery(ctx, ch, DiscoveryResult{LocalDone: true}) {
			if opts.Fetch {
				close(refreshInput)
				schedulerWG.Wait()
				fetchWG.Wait()
			}
			return
		}
		if opts.Fetch {
			close(refreshInput)
			schedulerWG.Wait()
			fetchWG.Wait()
		}
	}()

	return ch
}

// refreshJob is one checkout's turn on a fetch worker. A nil outcome makes the
// checkout its family's leader: the worker fetches before refreshing its status.
type refreshJob struct {
	repo         RepoInfo
	outcome      *familyOutcome
	confirmation *defaultBranchConfirmation // set for leaders only
}

// familyKey identifies checkouts that one fetch can serve: they share refs and
// track the same remote, which the fetch names.
type familyKey struct {
	coordinator string
	remote      string
}

func familyKeyOf(repo RepoInfo) familyKey {
	return familyKey{coordinator: repo.CoordinatorKey(), remote: repo.fetchRemote()}
}

// familyOutcome is the result of the one remote refresh shared by every checkout
// with the same familyKey. It is immutable once published.
type familyOutcome struct {
	revision uint64
	skipped  bool
	fetchErr error
	// fetchedAt is when a successful fetch started; zero if none ran.
	fetchedAt time.Time
	// noFetch means that no fetch was attempted, so no ref can have moved and the
	// first status read of each checkout stands.
	noFetch bool
	// defaultBranch is empty when the remote has no HEAD. A zero
	// defaultBranchCheckedAt means that nothing was confirmed.
	defaultBranch          string
	defaultBranchCheckedAt time.Time
}

// recentlyFetched reports whether discovery fetched leader's current remote
// within recentFetchWindow. A record for another remote, left by a branch switch,
// does not count, nor does one from the future, left by a clock change. An
// unreadable checkout has no known upstream, so its remote is not known either.
//
// The record is Fossor's own because FETCH_HEAD cannot answer this: it is per
// worktree, so it misses fetches run from siblings, and its mtime tells neither
// which remote was fetched nor whether all of it was. `git fetch fork` or
// `git fetch origin main` would make origin look recent. The cost is one redundant
// fetch after the user fetched by other means.
func recentlyFetched(leader RepoInfo, now time.Time) bool {
	if leader.Error != nil || leader.LastFetchedRemote != leader.fetchRemote() {
		return false
	}
	age := now.Sub(leader.LastFetchedAt)
	return age >= 0 && age < recentFetchWindow
}

// recentOutcome stands for the fetch that leader's record makes unnecessary. It
// shares the default branch leader knows, which a new sibling may lack.
func recentOutcome(leader RepoInfo) *familyOutcome {
	return &familyOutcome{
		noFetch:                true,
		defaultBranch:          leader.DefaultBranch,
		defaultBranchCheckedAt: leader.DefaultBranchCheckedAt,
	}
}

// applyDefaultBranch returns repo with the shared default branch if that was
// confirmed more recently than repo's own.
func (o *familyOutcome) applyDefaultBranch(repo RepoInfo) RepoInfo {
	if !o.defaultBranchCheckedAt.After(repo.DefaultBranchCheckedAt) {
		return repo
	}
	repo.DefaultBranchCheckedAt = o.defaultBranchCheckedAt
	if o.defaultBranch != "" {
		repo.DefaultBranch = o.defaultBranch
		if repo.Error == nil {
			repo.Status = computeStatus(repo)
		}
	}
	return repo
}

// unchangedResult completes repo from its first status read after an outcome
// without a fetch.
func (o *familyOutcome) unchangedResult(repo RepoInfo) DiscoveryResult {
	return DiscoveryResult{
		Repo:           o.applyDefaultBranch(repo),
		FetchErr:       o.fetchErr,
		Path:           repo.Path,
		Revision:       o.revision,
		CoordinatorKey: repo.CoordinatorKey(),
	}
}

// defaultBranchConfirmation is shared by all families of one coordinator key:
// the query always asks origin, whichever remote a family fetches.
type defaultBranchConfirmation struct {
	once      sync.Once
	branch    string
	checkedAt time.Time
}

// familyFetched tells the scheduler that a leader finished its family's fetch.
type familyFetched struct {
	key     familyKey
	outcome *familyOutcome
}

// remoteFamily is the scheduler's view of one familyKey.
type remoteFamily struct {
	outcome *familyOutcome // nil while the leader is queued or fetching
	waiting []RepoInfo
}

// dispatchRefreshes decouples local status workers from slow remote operations
// while keeping the number of active fetches bounded by fetchWorkers.
//
// The first checkout of a family to arrive leads it and fetches for everyone.
// Checkouts arriving before that fetch ends are parked here, not on a worker, so
// a large family cannot starve other repositories. Later ones reuse the outcome.
//
// The leader alone decides whether a recent fetch makes this one unnecessary:
//   - If it was recently fetched, so was every sibling, even one without a record
//     such as a new worktree: they share one ref store and remote.
//   - If it was not, a fetch runs even if a later sibling has a recent record.
//
// Members of a family without a fetch, such as a recently fetched one, need neither
// network nor a second status read, so their results go straight to results and
// never wait for a worker.
func dispatchRefreshes(ctx context.Context, input <-chan RepoInfo, fetched <-chan familyFetched, workers chan<- refreshJob, results chan<- DiscoveryResult) {
	defer close(workers)
	var pending []refreshJob
	var ready []DiscoveryResult
	families := make(map[familyKey]*remoteFamily)
	confirmations := make(map[string]*defaultBranchConfirmation) // by coordinator key
	unfetched := 0                                               // families whose leader is queued or fetching

	settle := func(repo RepoInfo, outcome *familyOutcome) {
		// A checkout whose first status read failed still gets its second one.
		if outcome.noFetch && repo.Error == nil {
			ready = append(ready, outcome.unchangedResult(repo))
		} else {
			pending = append(pending, refreshJob{repo: repo, outcome: outcome})
		}
	}
	accept := func(repo RepoInfo) {
		key := familyKeyOf(repo)
		family := families[key]
		if family == nil && recentlyFetched(repo, time.Now()) {
			family = &remoteFamily{outcome: recentOutcome(repo)}
			families[key] = family
		}
		switch {
		case family == nil:
			families[key] = &remoteFamily{}
			unfetched++
			confirmation := confirmations[key.coordinator]
			if confirmation == nil {
				confirmation = &defaultBranchConfirmation{}
				confirmations[key.coordinator] = confirmation
			}
			pending = append(pending, refreshJob{repo: repo, confirmation: confirmation})
		case family.outcome == nil:
			family.waiting = append(family.waiting, repo)
		default:
			settle(repo, family.outcome)
		}
	}
	publish := func(done familyFetched) {
		family := families[done.key]
		unfetched--
		for _, repo := range family.waiting {
			settle(repo, done.outcome)
		}
		family.waiting = nil
		family.outcome = done.outcome
		if done.outcome.skipped {
			// Nothing was fetched, so a checkout arriving later leads a new attempt.
			delete(families, done.key)
		}
	}

	for input != nil || len(pending) > 0 || len(ready) > 0 || unfetched > 0 {
		// Prefer accepting an already-waiting local result over dispatching another
		// fetch so remote backpressure cannot starve local discovery.
		select {
		case repo, ok := <-input:
			if !ok {
				input = nil
			} else {
				accept(repo)
			}
			continue
		default:
		}

		var output chan<- refreshJob
		var next refreshJob
		if len(pending) > 0 {
			output = workers
			next = pending[0]
		}
		var resultOutput chan<- DiscoveryResult
		var nextResult DiscoveryResult
		if len(ready) > 0 {
			resultOutput = results
			nextResult = ready[0]
		}
		select {
		case repo, ok := <-input:
			if !ok {
				input = nil
			} else {
				accept(repo)
			}
		case done := <-fetched:
			publish(done)
		case output <- next:
			pending = pending[1:]
		case resultOutput <- nextResult:
			ready = ready[1:]
		case <-ctx.Done():
			return
		}
	}
}

// fetchFamily performs the network part of a refresh once for every checkout
// sharing leader's familyKey. The coordinator key stays per repository, because
// fetches from different remotes still update one ref store.
//
// The first leader of a repository whose fetch succeeds decides whether to query
// the remote default branch. While its own confirmation is within
// remoteDefaultBranchTTL, that confirmation stands for every checkout and no query
// runs, even if siblings have none: they share origin and one set of refs.
// Otherwise one query runs. Leaders for other remotes wait for it and reuse the
// answer, so they hold at most one worker per remote.
//
// A repository without the leader's remote needs no fetch, and one without origin
// no query: there is nothing remote to compare with. A host that hosts reports as
// unresponsive is not contacted either, which is an error for a fetch.
func fetchFamily(ctx context.Context, leader RepoInfo, g Git, coordinator *OperationCoordinator, hosts *hostHealth, confirmation *defaultBranchConfirmation) *familyOutcome {
	outcome := &familyOutcome{}
	var startedAt time.Time
	var target remoteTarget
	fetch := func(ctx context.Context) error {
		var err error
		target, err = resolveRemote(ctx, g, leader)
		if err != nil {
			outcome.noFetch = true
			return nil
		}
		if hosts.unresponsive(target.host) {
			outcome.noFetch = true
			return &unresponsiveHostError{host: target.host}
		}
		startedAt = time.Now()
		err = boundedFetch(ctx, g, leader.Path, target)
		hosts.observe(target.host, err)
		return err
	}
	if coordinator != nil {
		var ran bool
		outcome.revision, ran, outcome.fetchErr = coordinator.Run(ctx, leader.CoordinatorKey(), false, fetch)
		if !ran {
			outcome.skipped = true
			return outcome
		}
	} else {
		outcome.fetchErr = fetch(ctx)
	}
	if outcome.fetchErr != nil || outcome.noFetch {
		return outcome
	}
	outcome.fetchedAt = startedAt
	confirmation.once.Do(func() {
		if time.Since(leader.DefaultBranchCheckedAt) < remoteDefaultBranchTTL {
			confirmation.branch = leader.DefaultBranch
			confirmation.checkedAt = leader.DefaultBranchCheckedAt
			return
		}
		origin := target
		if origin.name != "origin" {
			var err error
			if origin, err = lookUpRemote(ctx, g, leader.Path, "origin"); err != nil || hosts.unresponsive(origin.host) {
				return
			}
		}
		branch, err := boundedDefaultBranchQuery(ctx, g, leader.Path)
		hosts.observe(origin.host, err)
		switch {
		case err == nil && branch != "":
			confirmation.branch = branch
			confirmation.checkedAt = time.Now()
		case errors.Is(err, ErrNoRemoteHEAD):
			// The remote answered without a HEAD; keep local detection until the TTL.
			confirmation.checkedAt = time.Now()
		}
	})
	outcome.defaultBranch = confirmation.branch
	outcome.defaultBranchCheckedAt = confirmation.checkedAt
	return outcome
}

// refreshMember re-reads one checkout's status after its family's fetch and
// applies the shared outcome. If a user operation superseded the fetch, every
// checkout that was waiting for it is reported Skipped, without a status read.
func refreshMember(ctx context.Context, local RepoInfo, g Git, outcome *familyOutcome) DiscoveryResult {
	result := DiscoveryResult{Path: local.Path, Revision: outcome.revision, CoordinatorKey: local.CoordinatorKey()}
	if outcome.skipped {
		result.Skipped = true
		return result
	}
	if outcome.noFetch && local.Error == nil {
		return outcome.unchangedResult(local)
	}
	result.FetchErr = outcome.fetchErr
	info, err := g.RefreshStatus(ctx, local)
	if err != nil {
		info = local
		result.FetchErr = errors.Join(outcome.fetchErr, err)
	} else {
		info = outcome.applyDefaultBranch(info)
	}
	if !outcome.fetchedAt.IsZero() {
		info.LastFetchedAt = outcome.fetchedAt
		// The family was formed from local's remote; info may have moved on.
		info.LastFetchedRemote = local.fetchRemote()
	}
	result.Repo = info
	return result
}

func sendDiscovery(ctx context.Context, ch chan<- DiscoveryResult, result DiscoveryResult) bool {
	select {
	case ch <- result:
		return true
	case <-ctx.Done():
		return false
	}
}

func sendPath(ctx context.Context, ch chan<- string, path string) bool {
	select {
	case ch <- path:
		return true
	case <-ctx.Done():
		return false
	}
}

func sendRepo(ctx context.Context, ch chan<- RepoInfo, repo RepoInfo) bool {
	select {
	case ch <- repo:
		return true
	case <-ctx.Done():
		return false
	}
}

// findRepos passes each worktree candidate physically within root to yield
// as soon as it is found. It inspects only the filesystem: a .git directory or
// pointer file marks a candidate. It returns false if yield or ctx stopped it.
//
// A recursive walk does not look inside the repositories it finds, so their
// working trees are never read. Only root is exempt: the caller pointed at it, so
// its subdirectories are walked even if it is a repository itself.
func findRepos(ctx context.Context, root string, recursive bool, yield func(string) bool) bool {
	if recursive {
		stopped := false
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if !d.IsDir() {
				return nil
			}
			if path != root && d.Name() == ".git" {
				return filepath.SkipDir
			}
			// WalkDir reads a directory only after this callback accepts it.
			info, err := os.Lstat(filepath.Join(path, ".git"))
			if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) {
				return nil
			}
			if !yield(path) {
				stopped = true
				return filepath.SkipAll
			}
			if path != root {
				return filepath.SkipDir
			}
			return nil
		})
		return !stopped && ctx.Err() == nil
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		return true
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		gitDir := filepath.Join(root, e.Name(), ".git")
		if info, err := os.Stat(gitDir); err == nil && (info.IsDir() || info.Mode().IsRegular()) {
			if !yield(filepath.Join(root, e.Name())) {
				return false
			}
		}
	}
	return ctx.Err() == nil
}
