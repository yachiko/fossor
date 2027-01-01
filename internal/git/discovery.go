package git

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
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
	// discoveryBuffer is how many results can wait for the consumer, so that status
	// workers keep reading while the UI draws a slow frame. 256 is also the most that
	// a batching UI takes at once, and 1024 gained nothing beyond it there; see
	// BenchmarkDiscoverBuffer. A result takes about 300 bytes plus its strings, so
	// the buffer costs 76 KiB.
	discoveryBuffer = 256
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
	return discover(ctx, opts, discoveryBuffer)
}

func discover(ctx context.Context, opts DiscoveryOptions, buffer int) <-chan DiscoveryResult {
	ch := make(chan DiscoveryResult, buffer)

	go func() {
		defer close(ch)
		timing := newScanTiming(opts)
		defer timing.end(ctx)
		paths := make(chan string)
		var refreshInput chan checkout
		refreshes := make(chan refreshJob)
		fetched := make(chan familyFetched)
		hosts := newHostHealth()
		configs := newRemoteConfigs()
		var localWG, fetchWG, schedulerWG sync.WaitGroup

		for range localStatusWorkers {
			localWG.Add(1)
			go func() {
				defer localWG.Done()
				for path := range paths {
					read := timing.startRead(ctx, path)
					info, err := opts.Git.GetRepoInfo(read.ctx, path)
					read.done(info, err)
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
					sending := timing.now()
					sent := sendDiscovery(ctx, ch, DiscoveryResult{Repo: info, Path: path, Local: true})
					timing.waited(localPhase, sending)
					if !sent {
						return
					}
					if opts.Fetch && !sendCheckout(ctx, refreshInput, newCheckout(ctx, opts.Git, configs, info)) {
						return
					}
				}
			}()
		}

		if opts.Fetch {
			refreshInput = make(chan checkout)
			for range fetchWorkers {
				fetchWG.Add(1)
				go func() {
					defer fetchWG.Done()
					for job := range refreshes {
						outcome := job.outcome
						if outcome == nil {
							job.timing.start()
							outcome = fetchFamily(ctx, job.checkout, opts.Git, opts.Coordinator, hosts, job.confirmation, job.timing)
							job.timing.finish(ctx, outcome)
							done := familyFetched{leader: job.checkout, outcome: outcome}
							if outcome.noRemote {
								done.config = configs.load(ctx, opts.Git, job.repo)
							}
							select {
							case fetched <- done:
							case <-ctx.Done():
								return
							}
							if outcome.noRemote && job.guessed {
								continue // the scheduler queues it again
							}
						}
						result := refreshMember(ctx, job.repo, opts.Git, outcome, timing)
						sending := timing.now()
						sent := sendDiscovery(ctx, ch, result)
						timing.waited(remotePhase, sending)
						if !sent {
							return
						}
					}
				}()
			}
			schedulerWG.Add(1)
			go func() {
				defer schedulerWG.Done()
				dispatchRefreshes(ctx, refreshInput, fetched, refreshes, ch, timing)
			}()
		}

		// Candidates stream to status workers as the walk finds them; the
		// workers' first Git call rejects submodules and invalid directories.
		walked := findRepos(ctx, opts.RootDir, opts.Recursive, timing, func(path string) bool {
			found := timing.now()
			sent := sendPath(ctx, paths, path)
			timing.handedOver(found)
			return sent
		})
		timing.walkDone()
		close(paths)
		localWG.Wait()
		timing.localDone()
		if !walked {
			if opts.Fetch {
				close(refreshInput)
				schedulerWG.Wait()
				fetchWG.Wait()
			}
			return
		}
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
	checkout
	outcome      *familyOutcome
	confirmation *defaultBranchConfirmation // set for leaders only
	timing       *groupTiming               // set for leaders only
}

// familyKey identifies checkouts that one fetch can serve: they share refs and
// track the same remote, which the fetch names.
type familyKey struct {
	coordinator string
	remote      string
}

func (c checkout) familyKey() familyKey {
	return familyKey{coordinator: c.repo.CoordinatorKey(), remote: c.remote}
}

// familyOutcome is the result of the one remote refresh shared by every checkout
// with the same familyKey. It is immutable once published.
type familyOutcome struct {
	revision uint64
	skipped  bool
	fetchErr error
	// fetchedAt is when a successful fetch of fetchedRemote started. It is zero if
	// none ran or if it must not be recorded.
	fetchedAt     time.Time
	fetchedRemote string
	// noFetch means that no fetch was attempted, so no ref can have moved and the
	// first status read of each checkout stands.
	noFetch bool
	// noRemote means that there was no fetch because the remote does not exist.
	noRemote bool
	// defaultBranch is empty when the remote has no HEAD. A zero
	// defaultBranchCheckedAt means that nothing was confirmed.
	defaultBranch          string
	defaultBranchCheckedAt time.Time
}

// recentlyFetched reports whether discovery fetched the leader's current remote
// within recentFetchWindow. A record for another remote, left by a branch switch,
// does not count, nor does one from the future, left by a clock change. An
// unreadable checkout has no known upstream, so its remote is not known either.
// The record names the remote that was contacted. A wrong guess therefore never
// matches; once the scheduler has the right name, it asks again.
//
// The record is Fossor's own because FETCH_HEAD cannot answer this: it is per
// worktree, so it misses fetches run from siblings, and its mtime tells neither
// which remote was fetched nor whether all of it was. `git fetch fork` or
// `git fetch origin main` would make origin look recent. The cost is one redundant
// fetch after the user fetched by other means.
func recentlyFetched(leader checkout, now time.Time) bool {
	if leader.repo.Error != nil || leader.repo.LastFetchedRemote != leader.remote {
		return false
	}
	age := now.Sub(leader.repo.LastFetchedAt)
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

// familyFetched tells the scheduler that a leader finished its family's fetch. If
// the remote does not exist, members that guessed it have to be regrouped with
// config, which is nil if it cannot be read.
type familyFetched struct {
	leader  checkout
	outcome *familyOutcome
	config  *RemoteConfig
}

// remoteFamily is the scheduler's view of one familyKey.
type remoteFamily struct {
	outcome *familyOutcome // nil while the leader is queued or fetching
	waiting []checkout
	timing  *groupTiming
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
//
// If a family's remote does not exist, the members that guessed it join the
// families of the remotes that the configuration names for them.
func dispatchRefreshes(ctx context.Context, input <-chan checkout, fetched <-chan familyFetched, workers chan<- refreshJob, results chan<- DiscoveryResult, timing *scanTiming) {
	defer close(workers)
	var pending []refreshJob
	var ready []DiscoveryResult
	families := make(map[familyKey]*remoteFamily)
	confirmations := make(map[string]*defaultBranchConfirmation) // by coordinator key
	configs := make(map[string]*RemoteConfig)                    // by coordinator key; only after a missing remote
	unfetched := 0                                               // families whose leader is queued or fetching

	settle := func(c checkout, outcome *familyOutcome) {
		// A checkout whose first status read failed still gets its second one.
		if outcome.noFetch && c.repo.Error == nil {
			ready = append(ready, outcome.unchangedResult(c.repo))
		} else {
			pending = append(pending, refreshJob{checkout: c, outcome: outcome})
		}
	}
	accept := func(c checkout) {
		if config, ok := configs[c.repo.CoordinatorKey()]; ok {
			c = c.resolve(config)
		}
		key := c.familyKey()
		family := families[key]
		if family == nil && recentlyFetched(c, time.Now()) {
			family = &remoteFamily{outcome: recentOutcome(c.repo), timing: timing.group(c)}
			family.timing.recent()
			families[key] = family
		}
		switch {
		case family == nil:
			family = &remoteFamily{timing: timing.group(c)}
			families[key] = family
			unfetched++
			confirmation := confirmations[key.coordinator]
			if confirmation == nil {
				confirmation = &defaultBranchConfirmation{}
				confirmations[key.coordinator] = confirmation
			}
			pending = append(pending, refreshJob{checkout: c, confirmation: confirmation, timing: family.timing})
		case family.outcome == nil:
			family.waiting = append(family.waiting, c)
		default:
			settle(c, family.outcome)
		}
		family.timing.join()
	}
	publish := func(done familyFetched) {
		key := done.leader.familyKey()
		family := families[key]
		unfetched--
		if done.outcome.noRemote {
			configs[key.coordinator] = done.config
			if done.leader.guessed {
				delete(families, key)
				family.timing.leave(1)
				accept(done.leader)
			} else {
				family.outcome = done.outcome
			}
			family.timing.leave(len(family.waiting)) // accept counts them again
			for _, c := range family.waiting {
				accept(c)
			}
			return
		}
		for _, c := range family.waiting {
			settle(c, done.outcome)
		}
		family.waiting = nil
		family.outcome = done.outcome
		if done.outcome.skipped {
			// Nothing was fetched, so a checkout arriving later leads a new attempt.
			delete(families, key)
		}
	}

	for input != nil || len(pending) > 0 || len(ready) > 0 || unfetched > 0 {
		// Prefer accepting an already-waiting local result over dispatching another
		// fetch so remote backpressure cannot starve local discovery.
		select {
		case c, ok := <-input:
			if !ok {
				input = nil
			} else {
				accept(c)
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
		case c, ok := <-input:
			if !ok {
				input = nil
			} else {
				accept(c)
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
func fetchFamily(ctx context.Context, leading checkout, g Git, coordinator *OperationCoordinator, hosts *hostHealth, confirmation *defaultBranchConfirmation, timing *groupTiming) *familyOutcome {
	leader := leading.repo
	outcome := &familyOutcome{}
	var startedAt time.Time
	var target remoteTarget
	fetch := func(ctx context.Context) error {
		var err error
		target, err = lookUpRemote(ctx, g, leader.Path, leading.remote)
		if err != nil {
			outcome.noFetch, outcome.noRemote = true, true
			return nil
		}
		timing.contact(target.host)
		if hosts.unresponsive(target.host) {
			outcome.noFetch = true
			return &unresponsiveHostError{host: target.host}
		}
		startedAt = time.Now()
		err = boundedFetch(ctx, g, leader.Path, target)
		timing.fetched(startedAt)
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
	if !target.url {
		outcome.fetchedAt, outcome.fetchedRemote = startedAt, target.name
	}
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
		querying := timing.now()
		branch, err := boundedDefaultBranchQuery(ctx, g, leader.Path)
		timing.queried(querying)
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
func refreshMember(ctx context.Context, local RepoInfo, g Git, outcome *familyOutcome, timing *scanTiming) DiscoveryResult {
	result := DiscoveryResult{Path: local.Path, Revision: outcome.revision, CoordinatorKey: local.CoordinatorKey()}
	if outcome.skipped {
		result.Skipped = true
		return result
	}
	if outcome.noFetch && local.Error == nil {
		return outcome.unchangedResult(local)
	}
	result.FetchErr = outcome.fetchErr
	reading := timing.now()
	info, err := g.RefreshStatus(ctx, local)
	timing.reread(reading)
	if err != nil {
		info = local
		result.FetchErr = errors.Join(outcome.fetchErr, err)
	} else {
		info = outcome.applyDefaultBranch(info)
	}
	if !outcome.fetchedAt.IsZero() {
		info.LastFetchedAt = outcome.fetchedAt
		info.LastFetchedRemote = outcome.fetchedRemote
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

func sendCheckout(ctx context.Context, ch chan<- checkout, c checkout) bool {
	select {
	case ch <- c:
		return true
	case <-ctx.Done():
		return false
	}
}

// findRepos passes each worktree candidate within root to yield as soon as it is
// found. It inspects only the filesystem, see hasGitDir. It returns false if yield or
// ctx stopped it.
//
// Root may be a symbolic link, because the caller chose it; candidates are then
// named by their path through the link. Links below root are not followed: they can
// lead out of the tree or back into it.
//
// A recursive walk does not look inside the repositories it finds, so their
// working trees are never read. Only root is exempt: the caller pointed at it, so
// its subdirectories are walked even if it is a repository itself.
func findRepos(ctx context.Context, root string, recursive bool, timing *scanTiming, yield func(string) bool) bool {
	if recursive {
		return findReposRecursively(ctx, root, timing, yield)
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		return true
	}
	for _, e := range entries {
		timing.visited(e.IsDir())
		if !e.IsDir() {
			continue
		}
		path := filepath.Join(root, e.Name())
		if hasGitDir(path, os.Stat) && !yield(path) {
			return false
		}
	}
	return ctx.Err() == nil
}

func findReposRecursively(ctx context.Context, root string, timing *scanTiming, yield func(string) bool) bool {
	stopped := false
	visit := func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		timing.visited(d.IsDir())
		if !d.IsDir() {
			return nil
		}
		if d.Name() == ".git" {
			return filepath.SkipDir
		}
		// WalkDir reads a directory only after this callback accepts it.
		if !hasGitDir(path, os.Lstat) {
			return nil
		}
		if !yield(path) {
			stopped = true
			return filepath.SkipAll
		}
		return filepath.SkipDir
	}

	// WalkDir does not descend into a root that is a link, but ReadDir follows it, so
	// root is handled here and only its subdirectories are left to WalkDir.
	timing.visited(true)
	if ctx.Err() != nil || hasGitDir(root, os.Lstat) && !yield(root) {
		return false
	}
	entries, _ := os.ReadDir(root)
	for _, entry := range entries {
		if !entry.IsDir() {
			timing.visited(false)
			continue
		}
		_ = filepath.WalkDir(filepath.Join(root, entry.Name()), visit)
		if stopped || ctx.Err() != nil {
			return false
		}
	}
	return ctx.Err() == nil
}

// maxGitFileSize is far more than "gitdir: " and the longest path need.
const maxGitFileSize = 16 << 10

// hasGitDir reports whether dir has a .git that Git would use: a repository, or a
// file that points to one. An empty or dangling .git, left by an interrupted clone
// or a deleted repository, must not count. Git rejects it, so a recursive walk that
// stopped there would hide the repositories below. Worse, for an empty directory Git
// goes on to dir's parents, and may present a repository there as dir's own.
//
// stat is os.Stat to accept a .git that is a symbolic link, or os.Lstat. A directory
// without .git, which is nearly every one in a recursive walk, costs only this call.
func hasGitDir(dir string, stat func(string) (os.FileInfo, error)) bool {
	path := filepath.Join(dir, ".git")
	info, err := stat(path)
	switch {
	case err != nil:
		return false
	case info.IsDir():
		return isGitDir(path)
	case !info.Mode().IsRegular():
		return false
	}
	file, err := os.Open(path)
	if err != nil {
		return true // Git cannot read it either, and its error belongs on the screen
	}
	defer func() { _ = file.Close() }()
	content, err := io.ReadAll(io.LimitReader(file, maxGitFileSize))
	if err != nil {
		return true
	}
	target, ok := strings.CutPrefix(string(content), "gitdir: ")
	target = strings.TrimRight(target, "\r\n")
	if !ok || target == "" {
		return false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(dir, target)
	}
	return isGitDir(target)
}

// isGitDir applies the part of Git's own test that tells a Git directory from a
// leftover: HEAD exists, and so do the objects, which a linked worktree has in the
// directory that its commondir file names.
func isGitDir(path string) bool {
	exists := func(name string) bool {
		_, err := os.Lstat(filepath.Join(path, name))
		return err == nil
	}
	return exists("HEAD") && (exists("objects") || exists("commondir"))
}
