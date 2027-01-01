package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/yachiko/fossor/internal/gittest"
)

type discoveryTestGit struct {
	mu                 sync.Mutex
	fetched            []string
	fetchedRemotes     []string                                  // parallel to fetched
	remoteURL          func(path, remote string) (string, error) // nil: every remote exists, without a host
	remoteConfig       RemoteConfig                              // of every repository
	remoteConfigErr    error
	remoteConfigReads  int
	fetchErr           map[string]error
	infoErr            map[string]error
	infoHook           func(string)
	fetchHook          func(string)
	remoteDefault      string
	remoteDefaultErr   error
	remoteDefaultCalls int
	refreshStatusCalls int
	refreshErr         map[string]error
	statusErr          map[string]error
}

func (g *discoveryTestGit) GetRepoInfo(_ context.Context, path string) (RepoInfo, error) {
	g.mu.Lock()
	hook := g.infoHook
	err := g.infoErr[path]
	g.mu.Unlock()
	if hook != nil {
		hook(path)
	}
	if statusErr := g.statusErr[path]; statusErr != nil {
		return RepoInfo{Name: filepath.Base(path), Path: path, Status: StatusError, Error: statusErr}, err
	}
	return RepoInfo{Name: filepath.Base(path), Path: path, Branch: "main", DefaultBranch: "main", Status: StatusUpToDate}, err
}
func (g *discoveryTestGit) RefreshStatus(_ context.Context, repo RepoInfo) (RepoInfo, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.refreshStatusCalls++
	repo.Status = computeStatus(repo)
	return repo, g.refreshErr[repo.Path]
}
func (g *discoveryTestGit) DetectDefaultBranch(context.Context, string) string { return "main" }
func (g *discoveryTestGit) GetRemoteDefaultBranch(context.Context, string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.remoteDefaultCalls++
	return g.remoteDefault, g.remoteDefaultErr
}
func (g *discoveryTestGit) GetBranch(context.Context, string) (string, error) { return "main", nil }
func (g *discoveryTestGit) GetRemote(context.Context, string) (string, error) { return "origin", nil }
func (g *discoveryTestGit) GetAheadBehind(context.Context, string, string) (int, int, error) {
	return 0, 0, nil
}
func (g *discoveryTestGit) GetChanges(context.Context, string) ([]ChangeInfo, error) { return nil, nil }
func (g *discoveryTestGit) GetFileDiff(context.Context, string, string, bool) (string, error) {
	return "", nil
}
func (g *discoveryTestGit) GetStagedDiff(context.Context, string) (string, error) { return "", nil }
func (g *discoveryTestGit) GetStashes(context.Context, string) ([]StashInfo, error) {
	return nil, nil
}
func (g *discoveryTestGit) GetStashDiff(context.Context, string, string) (string, error) {
	return "", nil
}
func (g *discoveryTestGit) GetBranches(context.Context, string, string) ([]BranchInfo, error) {
	return nil, nil
}
func (g *discoveryTestGit) GetLog(context.Context, string, int) ([]CommitInfo, error) {
	return nil, nil
}
func (g *discoveryTestGit) Fetch(context.Context, string) error {
	return errors.New("background fetches must name their remote")
}
func (g *discoveryTestGit) RemoteURL(_ context.Context, path, remote string) (string, error) {
	if g.remoteURL == nil {
		return "", nil
	}
	return g.remoteURL(path, remote)
}
func (g *discoveryTestGit) RemoteConfig(context.Context, string) (RemoteConfig, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.remoteConfigReads++
	return g.remoteConfig, g.remoteConfigErr
}
func (g *discoveryTestGit) FetchRemote(_ context.Context, path, remote string) error {
	g.mu.Lock()
	g.fetched = append(g.fetched, path)
	g.fetchedRemotes = append(g.fetchedRemotes, remote)
	hook := g.fetchHook
	err := g.fetchErr[path]
	g.mu.Unlock()
	if hook != nil {
		hook(path)
	}
	return err
}

func TestDiscoverOverlapsLocalScanAndFetches(t *testing.T) {
	root := t.TempDir()
	first := filepath.Join(root, "one")
	second := filepath.Join(root, "two")
	for _, path := range []string{first, second} {
		if err := makeGitDir(filepath.Join(path, ".git")); err != nil {
			t.Fatal(err)
		}
	}

	releaseSecond := make(chan struct{})
	fetchStarted := make(chan string, 2)
	var mu sync.Mutex
	infoCalls := make(map[string]int)
	fetchErr := errors.New("offline")
	g := &discoveryTestGit{fetchErr: map[string]error{first: fetchErr}, infoErr: make(map[string]error)}
	g.infoHook = func(path string) {
		mu.Lock()
		infoCalls[path]++
		call := infoCalls[path]
		mu.Unlock()
		if path == second && call == 1 {
			<-releaseSecond
		}
	}
	g.fetchHook = func(path string) { fetchStarted <- path }

	ch := Discover(context.Background(), DiscoveryOptions{RootDir: root, Git: g, Fetch: true, Coordinator: NewOperationCoordinator()})
	result := <-ch
	if !result.Local || result.Path != first {
		t.Fatalf("first result = %#v, want local result for %s", result, first)
	}
	select {
	case path := <-fetchStarted:
		if path != first {
			t.Fatalf("fetch started for %s, want %s", path, first)
		}
	case <-time.After(time.Second):
		t.Fatal("fetch did not start while the second local status was blocked")
	}
	close(releaseSecond)

	localDone := false
	terminals := 0
	terminalResults := make(map[string]DiscoveryResult)
	for result := range ch {
		if result.LocalDone {
			localDone = true
		} else if !result.Local {
			terminals++
			terminalResults[result.Path] = result
		}
	}
	if !localDone || terminals != 2 {
		t.Fatalf("localDone=%v terminals=%d, want true and 2", localDone, terminals)
	}
	if !errors.Is(terminalResults[first].FetchErr, fetchErr) {
		t.Errorf("fetch error = %v, want %v", terminalResults[first].FetchErr, fetchErr)
	}
}

func TestDiscoverNoFetchIsLocalOnly(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "repo")
	if err := makeGitDir(filepath.Join(path, ".git")); err != nil {
		t.Fatal(err)
	}
	g := &discoveryTestGit{fetchErr: make(map[string]error), infoErr: make(map[string]error)}
	results := []DiscoveryResult{}
	for result := range Discover(context.Background(), DiscoveryOptions{RootDir: root, Git: g}) {
		results = append(results, result)
	}
	if len(results) != 2 || !results[0].Local || results[0].Path != path || !results[1].LocalDone {
		t.Fatalf("results = %#v, want one local result and local completion", results)
	}
	if len(g.fetched) != 0 {
		t.Fatalf("fetches = %v, want none", g.fetched)
	}
}

func TestDiscoverNoFetchUsesCachedDefaultBranch(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "repo")
	if err := makeGitDir(filepath.Join(path, ".git")); err != nil {
		t.Fatal(err)
	}
	g := &discoveryTestGit{fetchErr: make(map[string]error), infoErr: make(map[string]error)}
	checkedAt := time.Now().Add(-time.Hour)
	results := []DiscoveryResult{}
	for result := range Discover(context.Background(), DiscoveryOptions{
		RootDir: root,
		Git:     g,
		CachedRepos: map[string]RepoInfo{
			path: {Path: path, DefaultBranch: "develop", DefaultBranchCheckedAt: checkedAt},
		},
	}) {
		results = append(results, result)
	}
	if got := results[0].Repo; got.DefaultBranch != "develop" || got.Status != StatusNonDefault || !got.DefaultBranchCheckedAt.Equal(checkedAt) {
		t.Errorf("local repo = %#v, want cached default branch develop, its check time and non-default status", got)
	}
	if g.remoteDefaultCalls != 0 {
		t.Errorf("remote default queries = %d, want none", g.remoteDefaultCalls)
	}
}

func TestDiscoverKeepsErrorStatusWithCachedDefaultBranch(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "repo")
	if err := makeGitDir(filepath.Join(path, ".git")); err != nil {
		t.Fatal(err)
	}
	g := &discoveryTestGit{statusErr: map[string]error{path: errors.New("broken index")}}
	for result := range Discover(context.Background(), DiscoveryOptions{
		RootDir:     root,
		Git:         g,
		CachedRepos: map[string]RepoInfo{path: {Path: path, DefaultBranch: "develop"}},
	}) {
		if result.Local && result.Repo.Status != StatusError {
			t.Errorf("status = %v, want Error retained", result.Repo.Status)
		}
	}
}

func TestFindReposStreamsCandidatesAndStopsEarly(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a", "b", filepath.Join("nested", "c")} {
		if err := makeGitDir(filepath.Join(root, name, ".git")); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "nested", "c", "d.git"), nil, 0644); err != nil {
		t.Fatal(err)
	}

	var all []string
	if !findRepos(context.Background(), root, true, nil, func(path string) bool {
		all = append(all, path)
		return true
	}) {
		t.Fatal("complete walk reported stop")
	}
	if len(all) != 3 {
		t.Fatalf("candidates = %v, want a, b and nested/c", all)
	}

	var seen []string
	if findRepos(context.Background(), root, true, nil, func(path string) bool {
		seen = append(seen, path)
		return false
	}) {
		t.Fatal("stopped walk reported completion")
	}
	if len(seen) != 1 {
		t.Fatalf("candidates after stop = %v, want exactly one", seen)
	}
}

// makeGitDir creates the least that marks a repository for the directory walk.
func makeGitDir(path string) error {
	if err := os.MkdirAll(filepath.Join(path, "objects"), 0755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(path, "HEAD"), []byte("ref: refs/heads/main\n"), 0644)
}

// makeDirs creates directories below root, given as slash-separated paths. Those
// named .git mark repositories.
func makeDirs(t *testing.T, root string, dirs ...string) {
	t.Helper()
	for _, dir := range dirs {
		path, create := filepath.Join(root, filepath.FromSlash(dir)), func(path string) error { return os.MkdirAll(path, 0755) }
		if filepath.Base(path) == ".git" {
			create = makeGitDir
		}
		if err := create(path); err != nil {
			t.Fatal(err)
		}
	}
}

// expectRecursiveCandidates checks the exact candidates, in order, as
// slash-separated paths relative to root.
func expectRecursiveCandidates(t *testing.T, root string, want ...string) {
	t.Helper()
	expectCandidates(t, root, true, want...)
}

func expectCandidates(t *testing.T, root string, recursive bool, want ...string) {
	t.Helper()
	var got []string
	if !findRepos(context.Background(), root, recursive, nil, func(path string) bool {
		rel, err := filepath.Rel(root, path)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, filepath.ToSlash(rel))
		return true
	}) {
		t.Error("complete walk reported stop")
	}
	if !slices.Equal(got, want) {
		t.Errorf("candidates = %v, want %v", got, want)
	}
}

func TestFindReposRecursiveStopsAtRepositories(t *testing.T) {
	root := t.TempDir()
	makeDirs(t, root,
		"zeta/.git",
		"org/team/deep/.git",
		"org/app/.git",
		"org/app/.claude/worktrees/task/.git",
		"org/app/node_modules/a/b/c/.git",
		"linked/vendor/clone/.git",
		"alpha/.git",
		"plain/src",
		"alpha/.git/worktrees/linked",
	)
	if err := os.WriteFile(filepath.Join(root, "alpha", ".git", "worktrees", "linked", "HEAD"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "alpha", ".git", "worktrees", "linked", "commondir"), []byte("../..\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "linked", ".git"), []byte("gitdir: ../alpha/.git/worktrees/linked\n"), 0644); err != nil {
		t.Fatal(err)
	}
	expectRecursiveCandidates(t, root, "alpha", "linked", "org/app", "org/team/deep", "zeta")
}

func TestFindReposRecursiveDescendsIntoRootRepository(t *testing.T) {
	root := t.TempDir()
	makeDirs(t, root, ".git", ".git/modules/lib/.git", ".config/tool/.git", "clone/.git", "clone/nested/.git", "dir/other/.git")
	expectRecursiveCandidates(t, root, ".", ".config/tool", "clone", "dir/other")
}

// A search-only directory can be tested for .git but not listed, so finding it
// proves that a repository is recognized without reading its working tree.
func TestFindReposRecursiveDoesNotReadWorkingTrees(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory permissions")
	}
	root := t.TempDir()
	makeDirs(t, root, "plain/hidden/.git", "repo/.git", "repo/nested/.git", "sibling/.git")
	for name, mode := range map[string]os.FileMode{"plain": 0000, "repo": 0111} {
		dir := filepath.Join(root, name)
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0755) })
	}
	if _, err := os.ReadDir(filepath.Join(root, "repo")); err == nil {
		t.Skip("filesystem does not enforce directory permissions")
	}
	// The unreadable non-repository is skipped without aborting the walk.
	expectRecursiveCandidates(t, root, "repo", "sibling")
}

func TestFindReposRecursiveIgnoresSymlinks(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	makeDirs(t, outside, "repo/.git")
	makeDirs(t, root, "real/.git", "symlinked-git/inner/.git")
	for link, target := range map[string]string{
		"link-to-repo":       filepath.Join(outside, "repo"),
		"link-to-parent":     outside,
		"symlinked-git/.git": filepath.Join(outside, "repo", ".git"),
	} {
		if err := os.Symlink(target, filepath.Join(root, filepath.FromSlash(link))); err != nil {
			t.Fatal(err)
		}
	}
	// A symlinked .git marks no candidate, so the walk continues below it.
	expectRecursiveCandidates(t, root, "real", "symlinked-git/inner")
}

// bogusGitEntries are .git entries that Git does not accept, by kind. Each creates
// one at path.
func bogusGitEntries(t *testing.T) map[string]func(path string) error {
	missing := filepath.Join(t.TempDir(), "missing")
	file := func(content string) func(string) error {
		return func(path string) error { return os.WriteFile(path, []byte(content), 0644) }
	}
	mkdir := func(path string) error { return os.Mkdir(path, 0755) }
	return map[string]func(string) error{
		"empty-dir":  mkdir,
		"no-objects": func(path string) error { return errors.Join(mkdir(path), file("")(filepath.Join(path, "HEAD"))) },
		"no-head":    func(path string) error { return os.MkdirAll(filepath.Join(path, "objects"), 0755) },
		"empty-file": file(""),
		"other-text": file("notes\n"),
		"no-target":  file("gitdir: \n"),
		"dangling":   file("gitdir: " + missing + "\n"),
		"not-git":    file("gitdir: ..\n"),
		"broken-link": func(path string) error {
			if err := os.Symlink(missing, path); err != nil {
				return file("")(path) // no privilege to create links on Windows
			}
			return nil
		},
	}
}

func TestFindReposLooksBelowBogusGit(t *testing.T) {
	root := t.TempDir()
	var below []string
	for kind, create := range bogusGitEntries(t) {
		makeDirs(t, root, kind+"/group/repo/.git")
		if err := create(filepath.Join(root, kind, ".git")); err != nil {
			t.Fatal(err)
		}
		below = append(below, kind+"/group/repo")
	}
	slices.Sort(below)
	expectRecursiveCandidates(t, root, below...)
	expectCandidates(t, root, false)
}

// The walk must neither miss what Git accepts nor let Git answer for a parent
// repository, so this test compares both on real repositories.
func TestDiscoverBogusGitInsideRepository(t *testing.T) {
	root := t.TempDir()
	gittest.Init(t, root)
	gittest.Run(t, root, "worktree", "add", "worktree")
	gittest.Run(t, root, "-c", "protocol.file.allow=always", "submodule", "add", root, "module")
	want := []string{".", "worktree"} // Git rejects the submodule
	for kind, create := range bogusGitEntries(t) {
		repo := filepath.Join(root, kind, "repo")
		makeDirs(t, repo, ".")
		gittest.Init(t, repo)
		if err := create(filepath.Join(root, kind, ".git")); err != nil {
			t.Fatal(err)
		}
		want = append(want, kind+"/repo")
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		link = root
	}
	if !hasGitDir(filepath.Join(link, "module"), os.Lstat) {
		t.Error("a submodule is no repository for the walk")
	}
	var got []string
	for result := range Discover(context.Background(), DiscoveryOptions{RootDir: link, Recursive: true, Git: NewExecGit()}) {
		if !result.Local {
			continue
		}
		rel, err := filepath.Rel(link, result.Path)
		if err != nil || result.Repo.Error != nil {
			t.Errorf("%s: %v, %v", result.Path, err, result.Repo.Error)
		}
		got = append(got, filepath.ToSlash(rel))
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("rows = %v, want %v", got, want)
	}
}

func TestFindReposReportsUnreadableGitFile(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "repo", ".git")
	writeTestFile(t, path, "gitdir: elsewhere\n")
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(path); err == nil {
		t.Skip("permissions are not enforced")
	}
	expectRecursiveCandidates(t, root, "repo")
}

func TestFindReposFollowsSymlinkedRootOnly(t *testing.T) {
	parent := t.TempDir()
	real, link := filepath.Join(parent, "real"), filepath.Join(parent, "link")
	makeDirs(t, parent, "outside/.git", "real/app/.git", "real/group/deep/.git", "real/group/plain")
	for from, to := range map[string]string{
		link:                                   real,
		filepath.Join(parent, "indirect"):      link,
		filepath.Join(real, "to-outside"):      filepath.Join(parent, "outside"),
		filepath.Join(real, "loop"):            real,
		filepath.Join(real, "group", "loop"):   link,
		filepath.Join(real, "group", "broken"): filepath.Join(parent, "missing"),
	} {
		if err := os.Symlink(to, from); err != nil {
			t.Skip(err)
		}
	}
	for _, root := range []string{real, link, filepath.Join(parent, "indirect")} {
		expectRecursiveCandidates(t, root, "app", "group/deep")
		expectCandidates(t, root, false, "app")
	}

	// A root that is a repository is listed and searched, also through a link.
	makeDirs(t, real, ".git")
	expectRecursiveCandidates(t, link, ".", "app", "group/deep")
}

func TestFindReposRecursiveStopsOnCancellation(t *testing.T) {
	root := t.TempDir()
	makeDirs(t, root, "a/.git", "b/.git", "c/.git")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var seen []string
	if findRepos(ctx, root, true, nil, func(path string) bool {
		seen = append(seen, filepath.Base(path))
		if len(seen) == 2 {
			cancel()
		}
		return true
	}) {
		t.Error("canceled walk reported completion")
	}
	if !slices.Equal(seen, []string{"a", "b"}) {
		t.Errorf("candidates = %v, want a and b only", seen)
	}
}

// refreshRepo runs a lone checkout's refresh the way a fetch worker does.
func refreshRepo(ctx context.Context, local RepoInfo, g Git, coordinator *OperationCoordinator) DiscoveryResult {
	return refreshMember(ctx, local, g, fetchFamily(ctx, newCheckout(ctx, g, newRemoteConfigs(), local), g, coordinator, newHostHealth(), &defaultBranchConfirmation{}, nil), nil)
}

func TestRefreshRepoOnlyRereadsStatus(t *testing.T) {
	infoCalls := 0
	g := &discoveryTestGit{fetchErr: make(map[string]error), infoErr: make(map[string]error), remoteDefault: "main"}
	g.infoHook = func(string) { infoCalls++ }
	local := RepoInfo{Path: "/repo", Branch: "main", DefaultBranch: "main", CommonGitDir: "/repo/.git"}
	result := refreshRepo(context.Background(), local, g, nil)
	if infoCalls != 0 || g.refreshStatusCalls != 1 {
		t.Errorf("GetRepoInfo calls = %d, RefreshStatus calls = %d; want 0 and 1", infoCalls, g.refreshStatusCalls)
	}
	if result.Repo.CommonGitDir != local.CommonGitDir || result.CoordinatorKey != local.CommonGitDir {
		t.Errorf("result = %#v, want retained identity %s", result, local.CommonGitDir)
	}
}

func TestRefreshRepoUsesRemoteDefaultBranch(t *testing.T) {
	g := &discoveryTestGit{
		fetchErr:      make(map[string]error),
		infoErr:       make(map[string]error),
		remoteDefault: "develop",
	}
	result := refreshRepo(context.Background(), RepoInfo{Path: "/repo", Branch: "main", DefaultBranch: "main"}, g, nil)
	if result.FetchErr != nil {
		t.Fatalf("FetchErr = %v, want nil", result.FetchErr)
	}
	if result.Repo.DefaultBranch != "develop" || result.Repo.Status != StatusNonDefault {
		t.Errorf("repo = %#v, want remote default branch develop and non-default status", result.Repo)
	}
	if g.remoteDefaultCalls != 1 {
		t.Errorf("remote default queries = %d, want 1", g.remoteDefaultCalls)
	}
	if result.Repo.DefaultBranchCheckedAt.IsZero() {
		t.Error("confirmed default branch has no check time")
	}
}

func TestRefreshRepoSkipsRecentRemoteDefaultCheck(t *testing.T) {
	g := &discoveryTestGit{fetchErr: make(map[string]error), infoErr: make(map[string]error), remoteDefault: "develop"}
	checkedAt := time.Now().Add(-time.Hour)
	local := RepoInfo{Path: "/repo", Branch: "main", DefaultBranch: "main", DefaultBranchCheckedAt: checkedAt}
	result := refreshRepo(context.Background(), local, g, nil)
	if g.remoteDefaultCalls != 0 {
		t.Errorf("remote default queries = %d, want none within TTL", g.remoteDefaultCalls)
	}
	if result.Repo.DefaultBranch != "main" || !result.Repo.DefaultBranchCheckedAt.Equal(checkedAt) {
		t.Errorf("repo = %#v, want cached default and check time retained", result.Repo)
	}

	local.DefaultBranchCheckedAt = time.Now().Add(-remoteDefaultBranchTTL - time.Minute)
	if result := refreshRepo(context.Background(), local, g, nil); result.Repo.DefaultBranch != "develop" || g.remoteDefaultCalls != 1 {
		t.Errorf("expired check: repo = %#v, queries = %d; want develop after one query", result.Repo, g.remoteDefaultCalls)
	}
}

func TestRefreshRepoRecordsRemoteWithoutHEAD(t *testing.T) {
	g := &discoveryTestGit{fetchErr: make(map[string]error), infoErr: make(map[string]error), remoteDefaultErr: ErrNoRemoteHEAD}
	result := refreshRepo(context.Background(), RepoInfo{Path: "/repo", Branch: "main", DefaultBranch: "main"}, g, nil)
	if result.Repo.DefaultBranch != "main" || result.Repo.DefaultBranchCheckedAt.IsZero() {
		t.Errorf("repo = %#v, want local default kept and the check recorded", result.Repo)
	}
}

func TestRefreshRepoRetainsLocalDefaultWhenRemoteQueryFails(t *testing.T) {
	g := &discoveryTestGit{
		fetchErr:         make(map[string]error),
		infoErr:          make(map[string]error),
		remoteDefaultErr: errors.New("remote unavailable"),
	}
	result := refreshRepo(context.Background(), RepoInfo{Path: "/repo", Branch: "main", DefaultBranch: "develop"}, g, nil)
	if result.FetchErr != nil {
		t.Fatalf("FetchErr = %v, want nil", result.FetchErr)
	}
	if result.Repo.DefaultBranch != "develop" {
		t.Errorf("default branch = %q, want cached local value develop", result.Repo.DefaultBranch)
	}
}

func TestSkippedRefreshProducesTerminalResult(t *testing.T) {
	path := "/repo"
	coordinator := NewOperationCoordinator()
	coordinator.states[path] = &operationState{running: true, done: make(chan struct{})}
	g := &discoveryTestGit{fetchErr: make(map[string]error), infoErr: make(map[string]error)}
	resultCh := make(chan DiscoveryResult, 1)
	go func() {
		resultCh <- refreshRepo(context.Background(), RepoInfo{Path: path}, g, coordinator)
	}()

	deadline := time.After(time.Second)
	for {
		coordinator.mu.Lock()
		waiting := coordinator.states[path].lowWaiting > 0
		coordinator.mu.Unlock()
		if waiting {
			break
		}
		select {
		case <-deadline:
			t.Fatal("refresh did not queue behind the running operation")
		case <-time.After(time.Millisecond):
		}
	}
	coordinator.mu.Lock()
	state := coordinator.states[path]
	state.highWaiting = 1
	state.highGeneration++
	state.running = false
	close(state.done)
	coordinator.mu.Unlock()

	result := <-resultCh
	if !result.Skipped || result.Path != path {
		t.Fatalf("result = %#v, want skipped terminal result", result)
	}
	if len(g.fetched) != 0 {
		t.Fatalf("fetches = %v, want none", g.fetched)
	}
}

func (g *discoveryTestGit) Pull(context.Context, string) (string, error) { return "", nil }
func (g *discoveryTestGit) Push(context.Context, string) (string, error) { return "", nil }
func (g *discoveryTestGit) RunCommand(context.Context, string, ...string) (string, error) {
	return "", nil
}
func (g *discoveryTestGit) SwitchBranch(context.Context, string, string) (string, error) {
	return "", nil
}
func (g *discoveryTestGit) RunShellCommand(context.Context, string, string, ...string) (string, error) {
	return "", nil
}

// A UI that quits stops reading, which leaves the channel full and every worker
// blocked on it. Cancellation must still end them all.
func TestDiscoverCancelWithFullChannel(t *testing.T) {
	root := t.TempDir()
	makeCheckouts(t, root, "repo", discoveryBuffer+2*(localStatusWorkers+fetchWorkers))
	for _, fetch := range []bool{false, true} {
		before := runtime.NumGoroutine()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		ch := Discover(ctx, DiscoveryOptions{
			RootDir: root, Git: newFamilyTestGit(root), Fetch: fetch, Coordinator: NewOperationCoordinator(),
		})
		wait := func(what string, done func() bool) {
			t.Helper()
			for deadline := time.Now().Add(familyTestTimeout); !done(); time.Sleep(time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("fetch=%v: %s: %d results queued, %d goroutines, %d before", fetch, what, len(ch), runtime.NumGoroutine(), before)
				}
			}
		}
		wait("the channel did not fill", func() bool { return len(ch) == cap(ch) })
		cancel()
		wait("goroutines did not end", func() bool { return runtime.NumGoroutine() <= before })
		for range ch { // closed, so this ends
		}
	}
}
