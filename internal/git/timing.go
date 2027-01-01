package git

import (
	"cmp"
	"context"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/yachiko/fossor/internal/gitexec"
)

// scanTiming records where one scan spends its time and writes that to the debug
// log. A nil *scanTiming, which newScanTiming returns while debugging is off,
// records nothing: its methods neither allocate nor read the clock.
//
// It only observes. Nothing it measures may influence the scan. It logs paths,
// remote names and hosts, but no URLs and no error texts, which can contain
// credentials.
type scanTiming struct {
	log     *debugFile
	id      string
	started time.Time

	// Owned by the goroutine that walks the directories.
	dirs, files, candidates int
	walkWait                time.Duration

	mu     sync.Mutex // guards local
	local  []timedPath
	localN map[string]int // by result

	localWall time.Duration

	// Owned by the scheduler until the scan has ended.
	groups []*groupTiming

	// Nanoseconds, except for the count.
	uiWait              [2]atomic.Int64 // by phase
	rereads, rereadTime atomic.Int64
}

// scanPhase selects whose wait for the consumer is measured.
type scanPhase int

const (
	localPhase scanPhase = iota
	remotePhase
)

// slowestLogged is how many of the slowest repositories each phase lists.
const slowestLogged = 5

type timedPath struct {
	path string
	took time.Duration
}

var scanCount atomic.Int64

// newScanTiming starts the record of one scan.
func newScanTiming(opts DiscoveryOptions) *scanTiming {
	log := activeDebugLog.Load()
	if log == nil {
		return nil
	}
	log.scans.Add(1)
	version := gitVersion()
	t := &scanTiming{
		log: log,
		// The process ID tells scans of several runs and instances apart.
		id:      strconv.Itoa(os.Getpid()) + "." + strconv.FormatInt(scanCount.Add(1), 10),
		localN:  make(map[string]int),
		started: time.Now(),
	}
	fetchers := 0
	if opts.Fetch {
		fetchers = fetchWorkers
	}
	t.write(t.event("scan-start").
		text("root", opts.RootDir).
		text("recursive", strconv.FormatBool(opts.Recursive)).
		text("fetch", strconv.FormatBool(opts.Fetch)).
		count("cached_rows", len(opts.CachedRepos)).
		count("local_workers", localStatusWorkers).
		count("fetch_workers", fetchers).
		text("git_version", version))
	return t
}

// gitVersion asks Git once per process, and only while debugging.
var gitVersion = sync.OnceValue(func() string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := gitexec.Command(ctx, "--version").Output()
	if err != nil {
		return "unknown"
	}
	return strings.TrimPrefix(strings.TrimSpace(string(out)), "git version ")
})

// now is the current time, or zero if nothing is recorded.
func (t *scanTiming) now() time.Time {
	if t == nil {
		return time.Time{}
	}
	return time.Now()
}

// visited counts a directory entry that the walk looked at.
func (t *scanTiming) visited(isDir bool) {
	if t == nil {
		return
	}
	if isDir {
		t.dirs++
	} else {
		t.files++
	}
}

// handedOver counts a repository that the walk found at the given time and that a
// status worker has accepted since.
func (t *scanTiming) handedOver(found time.Time) {
	if t == nil {
		return
	}
	t.candidates++
	t.walkWait += time.Since(found)
}

func (t *scanTiming) walkDone() {
	if t == nil {
		return
	}
	t.write(t.event("walk").
		ms("walk_ms", time.Since(t.started)).
		ms("worker_wait_ms", t.walkWait).
		count("dirs", t.dirs).
		count("files", t.files).
		count("repos", t.candidates))
}

// waited adds the time since start to what the workers of phase spent waiting for
// the consumer to accept a result.
func (t *scanTiming) waited(phase scanPhase, start time.Time) {
	if t != nil {
		t.uiWait[phase].Add(int64(time.Since(start)))
	}
}

// readTiming measures one repository's first status read. Git must run with ctx
// for its processes to be counted.
type readTiming struct {
	ctx       context.Context
	timing    *scanTiming
	path      string
	started   time.Time
	processes *atomic.Int64
}

func (t *scanTiming) startRead(ctx context.Context, path string) readTiming {
	if t == nil {
		return readTiming{ctx: ctx}
	}
	processes := new(atomic.Int64)
	return readTiming{
		ctx:       context.WithValue(ctx, processCountKey{}, processes),
		timing:    t,
		path:      path,
		started:   time.Now(),
		processes: processes,
	}
}

func (r readTiming) done(info RepoInfo, err error) {
	t := r.timing
	if t == nil {
		return
	}
	took := time.Since(r.started)
	if err == nil {
		err = info.Error
	}
	result := timingResult(r.ctx, err)
	t.write(t.event("repo").
		text("path", r.path).
		text("result", result).
		ms("status_ms", took).
		count("git_processes", int(r.processes.Load())))
	t.mu.Lock()
	defer t.mu.Unlock()
	t.local = append(t.local, timedPath{r.path, took})
	t.localN[result]++
}

// localDone ends the local phase, after its last worker.
func (t *scanTiming) localDone() {
	if t == nil {
		return
	}
	t.localWall = time.Since(t.started)
	var sum time.Duration
	for _, r := range t.local {
		sum += r.took
	}
	t.write(t.event("local-summary").
		ms("wall_ms", t.localWall).
		ms("status_sum_ms", sum).
		ms("ui_wait_ms", time.Duration(t.uiWait[localPhase].Load())).
		count("repos", len(t.local)).
		count("rejected", t.localN["rejected"]).
		count("failed", len(t.local)-t.localN["ok"]-t.localN["rejected"]))
	t.slowest("local", t.local)
	t.log.flush() // the remote phase can take much longer
}

// groupTiming records one remote refresh shared by the checkouts of a family.
// Like scanTiming, it may be nil.
type groupTiming struct {
	leader  string
	remote  string
	host    string
	members int
	result  string // empty until the group is settled

	ready, started time.Time
	fetch, query   time.Duration
}

// group starts the record of a family, which is ready for a fetch worker now.
func (t *scanTiming) group(leader checkout) *groupTiming {
	if t == nil {
		return nil
	}
	group := &groupTiming{leader: leader.repo.Path, remote: leader.remote, ready: time.Now()}
	t.groups = append(t.groups, group)
	return group
}

func (g *groupTiming) join() {
	if g != nil {
		g.members++
	}
}

// leave removes checkouts that move to the family of another remote. A group that
// loses all of them is not logged.
func (g *groupTiming) leave(checkouts int) {
	if g != nil {
		g.members -= checkouts
	}
}

// recent marks a group that needs no fetch because of an earlier one.
func (g *groupTiming) recent() {
	if g != nil {
		g.result = "skipped-fresh"
	}
}

// start ends the group's wait for a fetch worker.
func (g *groupTiming) start() {
	if g != nil {
		g.started = time.Now()
	}
}

func (g *groupTiming) contact(host string) {
	if g != nil {
		g.host = host
	}
}

func (g *groupTiming) fetched(start time.Time) {
	if g != nil {
		g.fetch = max(time.Since(start), 1) // zero means none ran
	}
}

func (g *groupTiming) queried(start time.Time) {
	if g != nil {
		g.query = max(time.Since(start), 1)
	}
}

func (g *groupTiming) now() time.Time {
	if g == nil {
		return time.Time{}
	}
	return time.Now()
}

func (g *groupTiming) finish(ctx context.Context, outcome *familyOutcome) {
	if g == nil {
		return
	}
	var unresponsive *unresponsiveHostError
	switch {
	case ctx.Err() != nil && (outcome.skipped || outcome.fetchErr != nil):
		g.result = "cancelled"
	case outcome.skipped:
		g.result = "superseded"
	case outcome.noRemote:
		g.result = "no-remote"
	case errors.As(outcome.fetchErr, &unresponsive):
		g.result = "skipped-host"
	default:
		g.result = timingResult(ctx, outcome.fetchErr)
	}
}

// reread adds a status read made after a fetch.
func (t *scanTiming) reread(start time.Time) {
	if t != nil {
		t.rereads.Add(1)
		t.rereadTime.Add(int64(time.Since(start)))
	}
}

// end completes the record once all workers have returned.
func (t *scanTiming) end(ctx context.Context) {
	if t == nil {
		return
	}
	defer t.log.scans.Add(-1)
	total := time.Since(t.started)
	if len(t.groups) > 0 {
		t.remoteSummary(time.Since(t.groups[0].ready))
	}
	result := "complete"
	if ctx.Err() != nil {
		result = "cancelled"
	}
	t.write(t.event("scan-end").
		text("result", result).
		ms("local_ms", t.localWall).
		ms("total_ms", total))
	t.log.flush()
}

func (t *scanTiming) remoteSummary(wall time.Duration) {
	results := make(map[string]int)
	var fetchSum, querySum, queueMax time.Duration
	var busy []timedPath
	groups := 0
	for _, g := range t.groups {
		if g.members <= 0 {
			continue
		}
		groups++
		if g.result == "" {
			g.result = "cancelled" // the scan ended before the group's turn
		}
		results[g.result]++
		line := t.event("fetch").
			text("path", g.leader).
			text("remote", loggedRemote(g.remote))
		if g.host != "" {
			line = line.text("host", g.host)
		}
		line = line.count("members", g.members).text("result", g.result)
		if !g.started.IsZero() {
			queued := g.started.Sub(g.ready)
			queueMax = max(queueMax, queued)
			line = line.ms("queue_wait_ms", queued)
		}
		if g.fetch > 0 {
			fetchSum += g.fetch
			querySum += g.query
			busy = append(busy, timedPath{g.leader, g.fetch + g.query})
			line = line.ms("fetch_ms", g.fetch)
		}
		if g.query > 0 {
			line = line.ms("query_ms", g.query)
		}
		t.write(line)
	}
	t.write(t.event("remote-summary").
		ms("wall_ms", wall).
		ms("fetch_sum_ms", fetchSum).
		ms("query_sum_ms", querySum).
		ms("queue_wait_max_ms", queueMax).
		ms("reread_sum_ms", time.Duration(t.rereadTime.Load())).
		ms("ui_wait_ms", time.Duration(t.uiWait[remotePhase].Load())).
		count("rereads", int(t.rereads.Load())).
		count("groups", groups).
		count("fetched", len(busy)).
		count("failed", results["timeout"]+results["error"]).
		count("skipped_fresh", results["skipped-fresh"]).
		count("skipped_host", results["skipped-host"]).
		count("no_remote", results["no-remote"]).
		count("superseded", results["superseded"]).
		count("cancelled", results["cancelled"]))
	t.slowest("remote", busy)
}

// slowest lists the paths that took longest. It reorders paths.
func (t *scanTiming) slowest(phase string, paths []timedPath) {
	slices.SortFunc(paths, func(a, b timedPath) int { return cmp.Compare(b.took, a.took) })
	for i, p := range paths[:min(len(paths), slowestLogged)] {
		t.write(t.event("slowest").
			text("phase", phase).
			count("rank", i+1).
			ms("took_ms", p.took).
			text("path", p.path))
	}
}

// timingResult classifies err without quoting it.
func timingResult(ctx context.Context, err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, ErrNotWorktree):
		return "rejected"
	case errors.Is(ctx.Err(), context.Canceled):
		return "cancelled"
	case isRemoteTimeout(err):
		return "timeout"
	default:
		return "error"
	}
}

// loggedRemote hides a URL used in place of a remote name, or as one.
func loggedRemote(name string) string {
	if strings.ContainsAny(name, `:\@`) {
		return "(url)"
	}
	return name
}

// processCountKey is the context key of the *atomic.Int64 that counts the Git
// processes of one status read.
type processCountKey struct{}

// countProcess attributes a Git process to the status read that ctx belongs to.
func countProcess(ctx context.Context) {
	if activeDebugLog.Load() == nil {
		return
	}
	if processes, ok := ctx.Value(processCountKey{}).(*atomic.Int64); ok {
		processes.Add(1)
	}
}

// logLine is a sequence of space-separated key=value fields.
type logLine []byte

func (t *scanTiming) event(name string) logLine {
	return logLine("scan=" + t.id + " event=" + name)
}

func (t *scanTiming) write(line logLine) {
	t.log.write(line)
}

// text appends a value, as a Go string literal if it is empty or contains a space,
// a quote or anything unprintable. Control characters are replaced first.
func (l logLine) text(key, value string) logLine {
	value = Sanitize(value)
	l = l.key(key)
	if value == "" || strings.ContainsFunc(value, func(c rune) bool {
		return c == ' ' || c == '"' || !unicode.IsPrint(c)
	}) {
		return strconv.AppendQuote(l, value)
	}
	return append(l, value...)
}

func (l logLine) count(key string, n int) logLine {
	return strconv.AppendInt(l.key(key), int64(n), 10)
}

func (l logLine) ms(key string, d time.Duration) logLine {
	return strconv.AppendFloat(l.key(key), float64(d)/float64(time.Millisecond), 'f', 1, 64)
}

func (l logLine) key(key string) logLine {
	l = append(l, ' ')
	l = append(l, key...)
	return append(l, '=')
}
