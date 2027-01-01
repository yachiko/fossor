package git

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yachiko/fossor/internal/gittest"
)

// timingLine holds the fields of one record by key.
type timingLine map[string]string

func (l timingLine) number(t testing.TB, key string) float64 {
	t.Helper()
	n, err := strconv.ParseFloat(l[key], 64)
	if err != nil || n < 0 {
		t.Errorf("%s=%q in %v: want a non-negative number", key, l[key], l)
	}
	return n
}

// timingLog holds the records of one scan by event.
type timingLog map[string][]timingLine

func (log timingLog) one(t *testing.T, event string) timingLine {
	t.Helper()
	if len(log[event]) != 1 {
		t.Fatalf("%s lines = %v, want one", event, log[event])
	}
	return log[event][0]
}

// at returns the event's record for path.
func (log timingLog) at(t *testing.T, event, path string) timingLine {
	t.Helper()
	for _, line := range log[event] {
		if line["path"] == path {
			return line
		}
	}
	t.Fatalf("no %s line for %q in %v", event, path, log[event])
	return nil
}

func parseTimingLine(t testing.TB, line string) timingLine {
	t.Helper()
	stamp, rest, _ := strings.Cut(line, " ")
	if _, err := time.Parse(time.RFC3339, stamp); err != nil {
		t.Fatalf("line %q: %v", line, err)
	}
	fields := make(timingLine)
	for rest != "" {
		key, value, ok := strings.Cut(rest, "=")
		if !ok || key == "" || strings.ContainsAny(key, ` "`) {
			t.Fatalf("damaged line %q at %q", line, rest)
		}
		if strings.HasPrefix(value, `"`) {
			quoted, err := strconv.QuotedPrefix(value)
			if err != nil {
				t.Fatalf("line %q: %v", line, err)
			}
			rest = strings.TrimPrefix(value[len(quoted):], " ")
			value, _ = strconv.Unquote(quoted)
		} else {
			value, rest, _ = strings.Cut(value, " ")
		}
		if _, dup := fields[key]; dup {
			t.Fatalf("line %q repeats %s", line, key)
		}
		fields[key] = value
	}
	return fields
}

// readTimings parses the records of the only scan in the log and checks that its
// summaries agree with its other lines.
func readTimings(t *testing.T, path string) timingLog {
	t.Helper()
	log := make(timingLog)
	scan := ""
	for _, raw := range readLines(t, path) {
		line := parseTimingLine(t, raw)
		if scan == "" {
			scan = line["scan"]
		}
		if line["scan"] != scan || scan == "" {
			t.Errorf("line %q does not belong to scan %q", raw, scan)
		}
		for key := range line {
			if strings.HasSuffix(key, "_ms") {
				line.number(t, key)
				if _, decimals, _ := strings.Cut(line[key], "."); len(decimals) != 1 {
					t.Errorf("%s=%s, want one decimal", key, line[key])
				}
			}
		}
		log[line["event"]] = append(log[line["event"]], line)
	}

	count := func(event string, results ...string) int {
		n := 0
		for _, line := range log[event] {
			if slices.Contains(results, line["result"]) {
				n++
			}
		}
		return n
	}
	having := func(event, key string) int {
		n := 0
		for _, line := range log[event] {
			if _, ok := line[key]; ok {
				n++
			}
		}
		return n
	}
	expect := func(summary timingLine, want map[string]int) {
		t.Helper()
		for key, n := range want {
			if summary[key] != strconv.Itoa(n) {
				t.Errorf("%s: %s=%s, but the lines say %d", summary["event"], key, summary[key], n)
			}
		}
	}
	expect(log.one(t, "walk"), map[string]int{"repos": len(log["repo"])})
	expect(log.one(t, "local-summary"), map[string]int{
		"repos":    len(log["repo"]),
		"rejected": count("repo", "rejected"),
		"failed":   count("repo", "error", "timeout", "cancelled"),
	})
	if len(log["fetch"]) > 0 {
		expect(log.one(t, "remote-summary"), map[string]int{
			"groups":        len(log["fetch"]),
			"fetched":       having("fetch", "fetch_ms"),
			"failed":        count("fetch", "error", "timeout"),
			"skipped_fresh": count("fetch", "skipped-fresh"),
			"skipped_host":  count("fetch", "skipped-host"),
			"no_remote":     count("fetch", "no-remote"),
			"superseded":    count("fetch", "superseded"),
			"cancelled":     count("fetch", "cancelled"),
		})
	}
	slowest := make(map[string][]float64) // by phase
	for _, line := range log["slowest"] {
		slowest[line["phase"]] = append(slowest[line["phase"]], line.number(t, "took_ms"))
	}
	for phase, total := range map[string]int{"local": len(log["repo"]), "remote": having("fetch", "fetch_ms")} {
		took := slowest[phase]
		if len(took) != min(total, slowestLogged) || !slices.IsSortedFunc(took, func(a, b float64) int { return cmp.Compare(b, a) }) {
			t.Errorf("slowest %s repositories took %v, want %d in descending order", phase, took, min(total, slowestLogged))
		}
	}
	return log
}

func TestScanTimingRealGit(t *testing.T) {
	shortenRemoteTimeouts(t, time.Second)
	logPath := setDebugHome(t, "1")
	remotes, root := t.TempDir(), t.TempDir()
	repo := func(name, remote string) string {
		path := filepath.Join(root, name)
		gittest.Run(t, root, "init", path)
		gittest.Run(t, path, "config", "user.email", "test@example.com")
		gittest.Run(t, path, "config", "user.name", "Test")
		gittest.Run(t, path, "commit", "--allow-empty", "-m", "initial")
		if remote != "" {
			gittest.Run(t, path, "remote", "add", "origin", remote)
		}
		return path
	}
	bare := filepath.Join(remotes, "bare.git")
	gittest.Run(t, remotes, "init", "--bare", bare)
	addr, _ := silentServer(t)

	local := repo("local", bare)
	family := repo("family", bare)
	for _, name := range []string{"linked-1", "linked-2"} {
		gittest.Run(t, family, "worktree", "add", "-b", name, filepath.Join(root, name))
	}
	lonely := repo("lonely", "")
	dead := repo("dead", "http://user:secret@"+addr+"/private/project")
	fresh := repo("fresh", bare)
	missing := repo("missing", filepath.Join(remotes, "no-such.git"))
	// Plausible for the walk, but Git rejects this HEAD.
	makeDirs(t, root, "invalid/.git")
	writeTestFile(t, filepath.Join(root, "invalid", ".git", "HEAD"), "damaged\n")
	if err := os.WriteFile(filepath.Join(root, "file"), nil, 0644); err != nil {
		t.Fatal(err)
	}

	stop := StartDebugLog()
	defer stop()
	collectTerminals(t, Discover(context.Background(), DiscoveryOptions{
		RootDir: root, Git: NewExecGit(), Fetch: true, Coordinator: NewOperationCoordinator(),
		CachedRepos: cachedFetches("origin", time.Now().Add(-time.Minute), fresh),
	}), nil)

	// The record is complete as soon as the channel closes.
	log := readTimings(t, logPath)
	start := log.one(t, "scan-start")
	for key, want := range map[string]string{
		"root": root, "recursive": "false", "fetch": "true", "cached_rows": "1",
		"local_workers": strconv.Itoa(localStatusWorkers), "fetch_workers": strconv.Itoa(fetchWorkers),
	} {
		if start[key] != want {
			t.Errorf("scan-start: %s=%s, want %s", key, start[key], want)
		}
	}
	if !strings.Contains(gittest.Run(t, root, "--version"), start["git_version"]) {
		t.Errorf("git_version = %q", start["git_version"])
	}
	if walk := log.one(t, "walk"); walk["dirs"] != "9" || walk["files"] != "1" || walk["repos"] != "9" {
		t.Errorf("walk = %v, want 9 directories, 1 file and 9 repositories", walk)
	}
	if got := log.at(t, "repo", local); got["result"] != "ok" || got.number(t, "git_processes") < 2 || got.number(t, "status_ms") == 0 {
		t.Errorf("repo = %v, want a successful read by at least two processes", got)
	}
	if got := log.at(t, "repo", filepath.Join(root, "invalid")); got["result"] != "rejected" {
		t.Errorf("repo = %v, want it rejected", got)
	}

	if len(log["fetch"]) != 6 {
		t.Errorf("fetch groups = %v, want 6", log["fetch"])
	}
	for path, want := range map[string]string{
		local: "ok", lonely: "no-remote", dead: "timeout", fresh: "skipped-fresh", missing: "error",
	} {
		if got := log.at(t, "fetch", path); got["result"] != want || got["members"] != "1" || got["remote"] != "origin" {
			t.Errorf("fetch = %v, want one member and %s", got, want)
		}
	}
	if got := log.at(t, "fetch", dead); got["host"] != "127.0.0.1" || got.number(t, "fetch_ms") < 900 {
		t.Errorf("fetch = %v, want the host and about a second", got)
	}
	if got := log.at(t, "fetch", local); got.number(t, "query_ms") == 0 || got["host"] != "" {
		t.Errorf("fetch = %v, want a default branch query and no host", got)
	}
	if got := log.at(t, "fetch", fresh); got["fetch_ms"] != "" || got["queue_wait_ms"] != "" {
		t.Errorf("fetch = %v, want no durations", got)
	}
	members := 0.0
	for _, line := range log["fetch"] {
		members += line.number(t, "members")
	}
	if members != 8 {
		t.Errorf("members of all groups = %v, want the 8 listed checkouts", members)
	}
	end := log.one(t, "scan-end")
	if end["result"] != "complete" || end.number(t, "total_ms") < end.number(t, "local_ms") {
		t.Errorf("scan-end = %v", end)
	}

	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"user:", "secret", "://", "private/project", bare} {
		if strings.Contains(string(data), secret) {
			t.Errorf("the log contains %q:\n%s", secret, data)
		}
	}
}

// scanFake records a scan of root with a fake Git.
func scanFake(t *testing.T, ctx context.Context, root string, g Git) (timingLog, map[string]DiscoveryResult) {
	t.Helper()
	path := setDebugHome(t, "1")
	stop := StartDebugLog()
	terminals := collectTerminals(t, Discover(ctx, DiscoveryOptions{
		RootDir: root, Git: g, Fetch: true, Coordinator: NewOperationCoordinator(),
	}), nil)
	stop()
	return readTimings(t, path), terminals
}

func TestScanTimingHostShortCircuit(t *testing.T) {
	shortenRemoteTimeouts(t, testRemoteTimeout)
	root := t.TempDir()
	makeCheckouts(t, root, "dead", 5*fetchWorkers)
	g := hostTestGit(root)
	g.fetchFn = func(ctx context.Context, _ string) error { return timeOut(ctx) }
	log, terminals := scanFake(t, context.Background(), root, g)

	skipped := 0
	for _, result := range terminals {
		var unresponsive *unresponsiveHostError
		if errors.As(result.FetchErr, &unresponsive) {
			skipped++
		}
	}
	if summary := log.one(t, "remote-summary"); skipped == 0 || summary["skipped_host"] != strconv.Itoa(skipped) ||
		summary["fetched"] != strconv.Itoa(len(g.fetched)) {
		t.Errorf("summary = %v, want %d skipped and %d fetched", summary, skipped, len(g.fetched))
	}
	for _, line := range log["fetch"] {
		if line["host"] != "dead.example" {
			t.Errorf("fetch = %v, want the bare host", line)
		}
	}
}

func TestScanTimingQueueWait(t *testing.T) {
	const hold = 20 * time.Millisecond
	root := t.TempDir()
	makeCheckouts(t, root, "live", fetchWorkers+1)
	g := hostTestGit(root)
	release := make(chan struct{})
	g.fetchFn = func(context.Context, string) error {
		<-release
		return nil
	}
	path := setDebugHome(t, "1")
	stop := StartDebugLog()
	collectTerminals(t, Discover(context.Background(), DiscoveryOptions{RootDir: root, Git: g, Fetch: true}), func(result DiscoveryResult) {
		if result.LocalDone { // every fetch is running or queued
			time.Sleep(hold)
			close(release)
		}
	})
	stop()
	log := readTimings(t, path)
	// Only the fetch without a worker has to wait.
	if got := log.one(t, "remote-summary").number(t, "queue_wait_max_ms"); got < float64(hold/time.Millisecond) {
		t.Errorf("longest queue wait = %v ms, want at least %v", got, hold)
	}
}

func TestScanTimingRegroupedFamily(t *testing.T) {
	root := t.TempDir()
	makeCheckouts(t, root, "family", 4)
	g := newFamilyTestGit(root)
	g.upstreams = make(map[string]string)
	for i := range 4 {
		// Upstream suggests the remote "team", but it is called "team/fork".
		g.upstreams[filepath.Join(root, "family-0"+strconv.Itoa(i))] = "team/fork/main"
	}
	g.remoteConfig = RemoteConfig{Remotes: []string{"team/fork"}}
	g.remoteURL = func(path, remote string) (string, error) {
		if remote != "team/fork" {
			return noRemotes(path, remote)
		}
		return "git@fork.example:repo", nil
	}
	log, _ := scanFake(t, context.Background(), root, g)
	if got := log.one(t, "fetch"); got["remote"] != "team/fork" || got["members"] != "4" || got["host"] != "fork.example" {
		t.Errorf("fetch = %v, want one group of four", got)
	}
}

func TestScanTimingHidesUnsafeNames(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file names cannot contain control characters")
	}
	root := t.TempDir()
	hostile := makeCheckouts(t, root, "x\n\x1b[31m scan=9 event=\"fake\"", 1)[0]
	makeCheckouts(t, root, "url", 1)
	makeCheckouts(t, root, "control", 1)
	g := newFamilyTestGit(root)
	g.remoteConfig = RemoteConfig{BranchRemotes: map[string]string{"main": "https://user:secret@url.example/repo"}}
	g.upstreams = map[string]string{
		filepath.Join(root, "control-00"): "a\x1b]0;b\x07/main",
		hostile:                           "origin/main",
	}
	g.remoteURL = func(path, remote string) (string, error) {
		if strings.Contains(remote, "://") {
			return noRemotes(path, remote)
		}
		return "https://user:secret@bad\x1bhost/repo", nil
	}
	log, _ := scanFake(t, context.Background(), root, g)

	if got := log.at(t, "fetch", filepath.Join(root, "url-00")); got["remote"] != "(url)" || got["host"] != "url.example" {
		t.Errorf("fetch = %v, want a hidden URL", got)
	}
	if got := log.at(t, "fetch", filepath.Join(root, "control-00")); got["remote"] != "a?]0;b?" || got["host"] != "bad?host" {
		t.Errorf("fetch = %v, want sanitized names", got)
	}
	log.at(t, "repo", Sanitize(hostile))
	for event, lines := range log {
		for _, line := range lines {
			for key, value := range line {
				if containsControl(value) || strings.Contains(value, "secret") {
					t.Errorf("%s: %s=%q is unsafe", event, key, value)
				}
			}
		}
	}
}

// A user who quits a slow scan still gets its summary.
func TestScanTimingCancelledScan(t *testing.T) {
	root := t.TempDir()
	makeCheckouts(t, root, "dead", 3*fetchWorkers)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	g := hostTestGit(root)
	g.fetchFn = func(ctx context.Context, _ string) error { return timeOut(ctx) }
	path := setDebugHome(t, "1")
	stop := StartDebugLog()
	for result := range Discover(ctx, DiscoveryOptions{RootDir: root, Git: g, Fetch: true}) {
		if result.LocalDone {
			break // the consumer stops reading, as when the UI quits
		}
	}
	cancel()
	stop()
	log := readTimings(t, path)
	if end := log.one(t, "scan-end"); end["result"] != "cancelled" {
		t.Errorf("scan-end = %v, want it cancelled", end)
	}
	if got := log.one(t, "remote-summary"); got["cancelled"] != strconv.Itoa(3*fetchWorkers) {
		t.Errorf("remote-summary = %v, want every group cancelled", got)
	}
}

func TestScanTimingWithoutFetch(t *testing.T) {
	root := t.TempDir()
	makeCheckouts(t, root, "repo", 7)
	path := setDebugHome(t, "1")
	stop := StartDebugLog()
	collectTerminals(t, Discover(context.Background(), DiscoveryOptions{RootDir: root, Git: newFamilyTestGit(root)}), nil)
	stop()
	log := readTimings(t, path)
	if len(log["fetch"]) != 0 || len(log["remote-summary"]) != 0 || len(log["slowest"]) != slowestLogged {
		t.Errorf("log = %v, want a local phase only", log)
	}
}

func TestDisabledTimingCostsNothing(t *testing.T) {
	ctx := context.Background()
	if allocs := testing.AllocsPerRun(100, func() { countProcess(ctx) }); allocs != 0 {
		t.Errorf("allocations per Git process = %v, want none", allocs)
	}
	timing := newScanTiming(DiscoveryOptions{})
	if timing != nil {
		t.Fatal("timing is enabled")
	}
	outcome := &familyOutcome{}
	info := RepoInfo{Path: "/repo"}
	allocs := testing.AllocsPerRun(100, func() {
		timing.visited(true)
		timing.handedOver(timing.now())
		timing.walkDone()
		timing.startRead(ctx, info.Path).done(info, nil)
		timing.waited(localPhase, timing.now())
		timing.localDone()
		group := timing.group(checkout{repo: info})
		group.join()
		group.leave(1)
		group.recent()
		group.start()
		group.contact("host")
		group.fetched(time.Time{})
		group.queried(group.now())
		group.finish(ctx, outcome)
		timing.reread(timing.now())
		timing.end(ctx)
	})
	if allocs != 0 {
		t.Errorf("allocations per repository = %v, want none", allocs)
	}
	if !timing.now().IsZero() {
		t.Error("the clock was read")
	}
}

func BenchmarkDisabledProcessHook(b *testing.B) {
	ctx := context.Background()
	b.ReportAllocs()
	for b.Loop() {
		countProcess(ctx)
	}
}
