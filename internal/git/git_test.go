package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func setupTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	cmds := [][]string{
		{"git", "init"},
		{"git", "config", "user.email", "test@test.com"},
		{"git", "config", "user.name", "Test"},
		{"git", "commit", "--allow-empty", "-m", "initial commit"},
	}
	for _, args := range cmds {
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("setup %v: %s: %v", args, out, err)
		}
	}
	return dir
}

func TestGetBranch(t *testing.T) {
	dir := setupTestRepo(t)
	g := NewExecGit()
	branch, err := g.GetBranch(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	// Should be main or master depending on git config
	if branch != "main" && branch != "master" {
		t.Errorf("unexpected branch: %s", branch)
	}
}

func TestDetectDefaultBranch(t *testing.T) {
	dir := setupTestRepo(t)
	g := NewExecGit()
	branch := g.DetectDefaultBranch(context.Background(), dir)
	if branch != "main" && branch != "master" {
		t.Errorf("unexpected default branch: %s", branch)
	}
}

func TestDetectDefaultBranchFallbackUsesOneRefQuery(t *testing.T) {
	dir := setupTestRepo(t)
	g := NewExecGit()
	ctx := context.Background()
	if _, err := g.RunCommand(ctx, dir, "branch", "-M", "master"); err != nil {
		t.Fatal(err)
	}
	if got := g.detectDefaultBranch(ctx, dir, ""); got != "master" {
		t.Errorf("local fallback = %q, want master", got)
	}
	if _, err := g.RunCommand(ctx, dir, "update-ref", "refs/remotes/origin/develop", "HEAD"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.RunCommand(ctx, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/develop"); err != nil {
		t.Fatal(err)
	}
	// An empty common dir skips the loose-file fast path.
	if got := g.detectDefaultBranch(ctx, dir, ""); got != "develop" {
		t.Errorf("symref fallback = %q, want develop", got)
	}
}

func TestRefreshStatusRereadsCountsAndRetainsIdentity(t *testing.T) {
	root := t.TempDir()
	bare := filepath.Join(root, "remote.git")
	clone := filepath.Join(root, "clone")
	other := filepath.Join(root, "other")
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.email=test@test.com", "-c", "user.name=Test"}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	run(root, "init", "--bare", "--initial-branch=main", bare)
	run(root, "clone", bare, clone)
	run(clone, "commit", "--allow-empty", "-m", "initial")
	run(clone, "push", "origin", "main")
	run(root, "clone", bare, other)
	run(other, "commit", "--allow-empty", "-m", "upstream")
	run(other, "push", "origin", "main")

	g := NewExecGit()
	ctx := context.Background()
	before, err := g.GetRepoInfo(ctx, clone)
	if err != nil {
		t.Fatal(err)
	}
	before.DefaultBranch = "develop" // a remote-verified value must survive
	if err := g.Fetch(ctx, clone); err != nil {
		t.Fatal(err)
	}
	after, err := g.RefreshStatus(ctx, before)
	if err != nil {
		t.Fatal(err)
	}
	if after.Behind != 1 || after.CommonGitDir != before.CommonGitDir || after.DefaultBranch != "develop" || after.Status != StatusNonDefault {
		t.Errorf("refreshed = %#v, want behind 1 with retained identity and default branch", after)
	}
}

func TestResolveIdentityLegacyMatchesPathFormat(t *testing.T) {
	primary := setupTestRepo(t)
	linked := filepath.Join(t.TempDir(), "linked")
	g := NewExecGit()
	ctx := context.Background()
	if _, err := g.RunCommand(ctx, primary, "worktree", "add", "-b", "feature", linked); err != nil {
		t.Fatal(err)
	}
	// A symlinked path exercises canonicalization of the relative common dir.
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(primary, alias); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{primary, alias, linked} {
		want, err := g.resolveIdentity(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		got, err := g.resolveIdentityLegacy(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		if filepath.Clean(got.gitDir) != filepath.Clean(want.gitDir) || filepath.Clean(got.commonDir) != filepath.Clean(want.commonDir) {
			t.Errorf("%s: legacy identity = %#v, want %#v", path, got, want)
		}
	}
}

func TestGetRepoInfoRejectsUnrecognizedGitDirs(t *testing.T) {
	root := t.TempDir()
	empty := filepath.Join(root, "empty")
	dangling := filepath.Join(root, "dangling")
	if err := os.MkdirAll(filepath.Join(empty, ".git"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dangling, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dangling, ".git"), []byte("gitdir: "+filepath.Join(root, "missing")+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{empty, dangling} {
		if _, err := NewExecGit().GetRepoInfo(context.Background(), path); !errors.Is(err, ErrNotWorktree) {
			t.Errorf("%s: err = %v, want ErrNotWorktree", path, err)
		}
	}
}

func TestGetRepoInfoRejectsSubmodules(t *testing.T) {
	source := setupTestRepo(t)
	super := setupTestRepo(t)
	g := NewExecGit()
	ctx := context.Background()
	if _, err := g.RunCommand(ctx, super, "-c", "protocol.file.allow=always", "submodule", "add", source, "vendor/source"); err != nil {
		t.Fatal(err)
	}
	info, err := g.GetRepoInfo(ctx, filepath.Join(super, "vendor", "source"))
	if !errors.Is(err, ErrNotWorktree) || info.Status != StatusError {
		t.Errorf("submodule info = %#v, err = %v; want ErrNotWorktree", info, err)
	}
	if _, err := g.GetRepoInfo(ctx, super); err != nil {
		t.Errorf("superproject err = %v, want nil", err)
	}
}

func TestGetRemoteDefaultBranchDoesNotUpdateOriginHEAD(t *testing.T) {
	root := t.TempDir()
	bare := filepath.Join(root, "remote.git")
	clone := filepath.Join(root, "clone")
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	run(root, "init", "--bare", "--initial-branch=main", bare)
	run(root, "clone", bare, clone)
	run(clone, "config", "user.email", "test@test.com")
	run(clone, "config", "user.name", "Test")
	run(clone, "commit", "--allow-empty", "-m", "initial commit")
	run(clone, "push", "origin", "main")
	run(clone, "switch", "-c", "develop")
	run(clone, "push", "origin", "develop")
	run(bare, "symbolic-ref", "HEAD", "refs/heads/develop")

	headPath := filepath.Join(clone, ".git", "refs", "remotes", "origin", "HEAD")
	if _, err := os.Stat(headPath); !os.IsNotExist(err) {
		t.Fatalf("origin HEAD exists before query: %v", err)
	}
	branch, err := NewExecGit().GetRemoteDefaultBranch(context.Background(), clone)
	if err != nil {
		t.Fatal(err)
	}
	if branch != "develop" {
		t.Errorf("default branch = %q, want develop", branch)
	}
	if _, err := os.Stat(headPath); !os.IsNotExist(err) {
		t.Errorf("GetRemoteDefaultBranch created refs/remotes/origin/HEAD: %v", err)
	}
}

func TestGetChanges(t *testing.T) {
	dir := setupTestRepo(t)
	g := NewExecGit()

	// No changes initially
	changes, err := g.GetChanges(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 0 {
		t.Errorf("expected 0 changes, got %d", len(changes))
	}

	// Create an untracked file
	if err := os.WriteFile(filepath.Join(dir, "newfile.txt"), []byte("hello"), 0644); err != nil {
		t.Fatal(err)
	}

	changes, err = g.GetChanges(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 {
		t.Errorf("expected 1 change, got %d", len(changes))
	}
}

func TestGetChangesUsesRenameDestinationPath(t *testing.T) {
	dir := setupTestRepo(t)
	g := NewExecGit()
	ctx := context.Background()

	if err := os.WriteFile(filepath.Join(dir, "renamed.txt"), []byte("contents\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := g.RunCommand(ctx, dir, "add", "renamed.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.RunCommand(ctx, dir, "commit", "-m", "add rename fixture"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.RunCommand(ctx, dir, "mv", "renamed.txt", "renamed-to.txt"); err != nil {
		t.Fatal(err)
	}

	changes, err := g.GetChanges(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 || changes[0].Staged != 'R' || changes[0].DestinationPath != "renamed-to.txt" {
		t.Fatalf("GetChanges() = %#v, want staged rename to renamed-to.txt", changes)
	}
	diff, err := g.GetFileDiff(ctx, dir, changes[0].DestinationPath, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(diff, "+contents") {
		t.Errorf("GetFileDiff() = %q, want destination contents", diff)
	}
}

func TestReadOnlyManageQueries(t *testing.T) {
	dir := setupTestRepo(t)
	g := NewExecGit()
	ctx := context.Background()

	if err := os.WriteFile(filepath.Join(dir, "untracked.txt"), []byte("new file\n"), 0644); err != nil {
		t.Fatal(err)
	}
	diff, err := g.GetFileDiff(ctx, dir, "untracked.txt", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(diff, "+new file") {
		t.Errorf("untracked diff = %q, want file contents", diff)
	}

	if err := os.WriteFile(filepath.Join(dir, "staged.txt"), []byte("staged\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := g.RunCommand(ctx, dir, "add", "staged.txt"); err != nil {
		t.Fatal(err)
	}
	staged, err := g.GetStagedDiff(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(staged, "+staged") {
		t.Errorf("staged diff = %q, want staged contents", staged)
	}

	if _, err := g.RunCommand(ctx, dir, "stash", "push", "-m", "query stash"); err != nil {
		t.Fatal(err)
	}
	stashes, err := g.GetStashes(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(stashes) != 1 || stashes[0].Ref != "stash@{0}" || !strings.Contains(stashes[0].Message, "query stash") {
		t.Fatalf("stashes = %#v", stashes)
	}
	stashDiff, err := g.GetStashDiff(ctx, dir, stashes[0].Ref)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stashDiff, "+staged") {
		t.Errorf("stash diff = %q, want stashed contents", stashDiff)
	}

	defaultBranch, err := g.GetBranch(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.RunCommand(ctx, dir, "switch", "-c", "feature"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.RunCommand(ctx, dir, "commit", "--allow-empty", "-m", "feature commit"); err != nil {
		t.Fatal(err)
	}
	branches, err := g.GetBranches(ctx, dir, defaultBranch)
	if err != nil {
		t.Fatal(err)
	}
	var feature BranchInfo
	for _, branch := range branches {
		if branch.Name == "feature" {
			feature = branch
			break
		}
	}
	if !feature.IsCurrent || feature.Merged || feature.Ahead != 1 || feature.Behind != 0 || feature.ComparisonError != nil {
		t.Errorf("feature branch = %#v", feature)
	}
	branches, err = g.GetBranches(ctx, dir, "missing-default")
	if err != nil {
		t.Fatal(err)
	}
	if len(branches) == 0 || branches[0].MergedError == nil || branches[0].ComparisonError == nil {
		t.Errorf("missing default comparison = %#v, want per-branch errors", branches)
	}
}

func TestGetFileDiffForSubmodule(t *testing.T) {
	ctx := context.Background()
	g := NewExecGit()
	source := setupTestRepo(t)
	destination := setupTestRepo(t)

	if _, err := g.RunCommand(ctx, destination, "-c", "protocol.file.allow=always", "submodule", "add", source, "vendor/source"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.RunCommand(ctx, destination, "commit", "-am", "add submodule"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.RunCommand(ctx, source, "commit", "--allow-empty", "-m", "submodule update"); err != nil {
		t.Fatal(err)
	}
	updated, err := g.RunCommand(ctx, source, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.RunCommand(ctx, destination, "-C", "vendor/source", "fetch", "origin"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.RunCommand(ctx, destination, "-C", "vendor/source", "reset", "--hard", updated); err != nil {
		t.Fatal(err)
	}

	diff, err := g.GetFileDiff(ctx, destination, "vendor/source", true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(diff, "Submodule vendor/source") || !strings.Contains(diff, "submodule update") {
		t.Errorf("submodule diff = %q", diff)
	}
}

func TestTryClearStaleLocksHonorsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := tryClearStaleLocks(ctx, t.TempDir())
	if err != context.Canceled {
		t.Fatalf("tryClearStaleLocks error = %v, want context.Canceled", err)
	}
}

func TestGetRepoInfo(t *testing.T) {
	dir := setupTestRepo(t)
	g := NewExecGit()

	info, err := g.GetRepoInfo(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if info.Name == "" {
		t.Error("expected non-empty name")
	}
	if info.Branch == "" {
		t.Error("expected non-empty branch")
	}
	// No remote, so ahead/behind should be 0
	if info.Ahead != 0 || info.Behind != 0 {
		t.Errorf("expected 0 ahead/behind, got %d/%d", info.Ahead, info.Behind)
	}
}

func TestGetLog(t *testing.T) {
	dir := setupTestRepo(t)
	g := NewExecGit()

	commits, err := g.GetLog(context.Background(), dir, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(commits) != 1 {
		t.Errorf("expected 1 commit, got %d", len(commits))
	}
	if commits[0].Subject != "initial commit" {
		t.Errorf("unexpected commit subject: %s", commits[0].Subject)
	}
}

func TestDiscovery(t *testing.T) {
	root := t.TempDir()

	// Create 3 repos
	for _, name := range []string{"repo-a", "repo-b", "repo-c"} {
		dir := filepath.Join(root, name)
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
		cmds := [][]string{
			{"git", "init"},
			{"git", "config", "user.email", "test@test.com"},
			{"git", "config", "user.name", "Test"},
			{"git", "commit", "--allow-empty", "-m", "init"},
		}
		for _, args := range cmds {
			cmd := exec.Command(args[0], args[1:]...)
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("setup %s %v: %s: %v", name, args, out, err)
			}
		}
	}

	// Also create a non-repo directory
	if err := os.Mkdir(filepath.Join(root, "not-a-repo"), 0755); err != nil {
		t.Fatalf("mkdir not-a-repo: %v", err)
	}

	g := NewExecGit()
	ch := Discover(context.Background(), DiscoveryOptions{
		RootDir:   root,
		Recursive: false,
		Git:       g,
	})

	var found []string
	for result := range ch {
		if result.Local {
			found = append(found, result.Repo.Name)
		}
	}

	if len(found) != 3 {
		t.Errorf("expected 3 repos, found %d: %v", len(found), found)
	}
}

func TestDiscoveryFindsLinkedWorktreesAndExcludesSubmodules(t *testing.T) {
	root := t.TempDir()
	primary := filepath.Join(root, "primary")
	linked := filepath.Join(root, "linked")
	outside := filepath.Join(t.TempDir(), "outside")
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	run(root, "init", "--initial-branch=main", primary)
	run(primary, "config", "user.email", "test@test.com")
	run(primary, "config", "user.name", "Test")
	run(primary, "commit", "--allow-empty", "-m", "initial")
	run(primary, "worktree", "add", "-b", "feature", linked)
	run(primary, "worktree", "add", "-b", "outside", outside)

	source := setupTestRepo(t)
	run(root, "-C", primary, "-c", "protocol.file.allow=always", "submodule", "add", source, "vendor/source")
	run(primary, "commit", "-am", "add submodule")

	infos := map[string]RepoInfo{}
	for result := range Discover(context.Background(), DiscoveryOptions{RootDir: root, Recursive: true, Git: NewExecGit()}) {
		if result.Local {
			infos[result.Repo.Path] = result.Repo
		}
	}
	if len(infos) != 2 {
		t.Fatalf("discovered %d worktrees, want primary and linked: %#v", len(infos), infos)
	}
	primaryInfo, ok := infos[primary]
	if !ok || primaryInfo.LinkedWorktree || primaryInfo.CommonGitDir == "" {
		t.Errorf("primary info = %#v", primaryInfo)
	}
	linkedInfo, ok := infos[linked]
	if !ok || !linkedInfo.LinkedWorktree || linkedInfo.CommonGitDir != primaryInfo.CommonGitDir {
		t.Errorf("linked info = %#v, primary = %#v", linkedInfo, primaryInfo)
	}
	if _, ok := infos[outside]; ok {
		t.Error("worktree outside selected root was discovered")
	}
}

func TestTryClearStaleLocksInLinkedWorktree(t *testing.T) {
	orig := staleLockThreshold
	staleLockThreshold = 50 * time.Millisecond
	t.Cleanup(func() { staleLockThreshold = orig })
	primary := setupTestRepo(t)
	linked := filepath.Join(t.TempDir(), "linked")
	cmd := exec.Command("git", "worktree", "add", "-b", "feature", linked)
	cmd.Dir = primary
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("worktree add: %s: %v", out, err)
	}
	identity, err := NewExecGit().resolveIdentity(context.Background(), linked)
	if err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(identity.gitDir, "index.lock")
	if err := os.WriteFile(lock, nil, 0644); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Second)
	if err := os.Chtimes(lock, past, past); err != nil {
		t.Fatal(err)
	}
	cleared, err := tryClearStaleLocks(context.Background(), linked)
	if err != nil || len(cleared) != 1 || cleared[0] != lock {
		t.Fatalf("cleared=%v err=%v, want %s", cleared, err, lock)
	}
}

func TestSwitchBranch(t *testing.T) {
	dir := setupTestRepo(t)
	g := NewExecGit()
	ctx := context.Background()

	// Create a feature branch and switch to it
	_, err := g.RunCommand(ctx, dir, "checkout", "-b", "feature")
	if err != nil {
		t.Fatal(err)
	}
	branch, _ := g.GetBranch(ctx, dir)
	if branch != "feature" {
		t.Fatalf("expected feature, got %s", branch)
	}

	// Switch back to default
	defaultBranch := g.DetectDefaultBranch(ctx, dir)
	_, err = g.SwitchBranch(ctx, dir, defaultBranch)
	if err != nil {
		t.Fatal(err)
	}
	branch, _ = g.GetBranch(ctx, dir)
	if branch != defaultBranch {
		t.Errorf("expected %s, got %s", defaultBranch, branch)
	}
}

func TestRunShellCommand(t *testing.T) {
	dir := setupTestRepo(t)
	g := NewExecGit()
	ctx := context.Background()

	out, err := g.RunShellCommand(ctx, dir, "ls", "-la")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, ".git") {
		t.Errorf("expected .git in ls output, got: %s", out)
	}
}

func TestComputeStatus(t *testing.T) {
	tests := []struct {
		name   string
		info   RepoInfo
		expect RepoStatus
	}{
		{"up to date", RepoInfo{Branch: "main", DefaultBranch: "main"}, StatusUpToDate},
		{"ahead", RepoInfo{Branch: "main", DefaultBranch: "main", Ahead: 2}, StatusAhead},
		{"behind", RepoInfo{Branch: "main", DefaultBranch: "main", Behind: 3}, StatusBehind},
		{"diverged", RepoInfo{Branch: "main", DefaultBranch: "main", Ahead: 1, Behind: 1}, StatusDiverged},
		{"non-default branch", RepoInfo{Branch: "feat", DefaultBranch: "main"}, StatusNonDefault},
		{"dirty", RepoInfo{Branch: "main", DefaultBranch: "main", Changes: 5}, StatusDirty},
		{
			"dirty + non-default returns non-default (checked first)",
			RepoInfo{Branch: "feat", DefaultBranch: "main", Changes: 10},
			StatusNonDefault,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := computeStatus(tt.info)
			if got != tt.expect {
				t.Errorf("computeStatus(%+v) = %s, want %s", tt.info, got, tt.expect)
			}
		})
	}
}

func TestSanitize(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"plain ascii", "plain ascii"},
		{"valid Unicode 🚀 Łukasz", "valid Unicode 🚀 Łukasz"},
		{"with\ttab", "with\ttab"},
		{"esc \x1b[2J clear", "esc ?[2J clear"},
		{"bel\x07 newline\n cr\r", "bel? newline? cr?"},
		{"del\x7f", "del?"},
		{"malformed C1 \x9bevil", "malformed C1 �evil"},
		{"encoded C1 \u009bevil", "encoded C1 ?evil"},
		{"", ""},
	}
	for _, c := range cases {
		if got := Sanitize(c.in); got != c.want {
			t.Errorf("Sanitize(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestGetLogPreservesRawCommitFields(t *testing.T) {
	dir := setupTestRepo(t)
	// Plant a commit with ANSI escape in subject and author.
	cmds := [][]string{
		{"git", "config", "user.email", "evil@example.com"},
		{"git", "config", "user.name", "Mal\x1b[31mlory"},
		{"git", "commit", "--allow-empty", "-m", "subject \x1b[2J\x1b[H pwned"},
	}
	for _, args := range cmds {
		c := exec.Command(args[0], args[1:]...)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("setup %v: %s: %v", args, out, err)
		}
	}
	g := NewExecGit()
	commits, err := g.GetLog(context.Background(), dir, 1)
	if err != nil || len(commits) != 1 {
		t.Fatalf("GetLog: err=%v len=%d", err, len(commits))
	}
	if !containsControl(commits[0].Subject) {
		t.Errorf("Subject was unexpectedly sanitized: %q", commits[0].Subject)
	}
	if !containsControl(commits[0].Author) {
		t.Errorf("Author was unexpectedly sanitized: %q", commits[0].Author)
	}
}

func TestDetectDefaultBranchPreservesRawPoisonedHEAD(t *testing.T) {
	dir := setupTestRepo(t)
	// Plant a poisoned refs/remotes/origin/HEAD whose ref name is an arg-injection payload.
	headPath := filepath.Join(dir, ".git", "refs", "remotes", "origin")
	if err := os.MkdirAll(headPath, 0755); err != nil {
		t.Fatal(err)
	}
	const poisoned = "ref: refs/remotes/origin/--exec=\x1b[Aevil\n"
	if err := os.WriteFile(filepath.Join(headPath, "HEAD"), []byte(poisoned), 0644); err != nil {
		t.Fatal(err)
	}
	g := NewExecGit()
	got := g.DetectDefaultBranch(context.Background(), dir)
	if !containsControl(got) {
		t.Errorf("DetectDefaultBranch was unexpectedly sanitized: %q", got)
	}
	// Note: the leading "--" is intentionally still allowed through here; PR-2
	// addresses that with the -- separator on the consumer side.
}

// containsControl reports whether s contains any C0/C1 control byte or DEL.
func containsControl(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\t' {
			continue
		}
		if c < 0x20 || c == 0x7f || (c >= 0x80 && c < 0xa0) {
			return true
		}
	}
	return false
}

func TestLooksLikeLockError(t *testing.T) {
	tests := []struct {
		stderr string
		want   bool
	}{
		{"fatal: Unable to create '/foo/.git/index.lock': File exists.", true},
		{"Another git process seems to be running in this repository", true},
		{"fatal: could not lock config file .git/config", true},
		{"error: cannot lock ref 'refs/heads/main'", true},
		{"fatal: not a git repository", false},
		{"Updating ab12cd3..ef45gh6", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := looksLikeLockError(tt.stderr); got != tt.want {
			t.Errorf("looksLikeLockError(%q) = %v, want %v", tt.stderr, got, tt.want)
		}
	}
}

func TestTryClearStaleLocks(t *testing.T) {
	// Shorten the threshold so the test runs fast without sleeping seconds.
	orig := staleLockThreshold
	staleLockThreshold = 50 * time.Millisecond
	t.Cleanup(func() { staleLockThreshold = orig })

	makeRepoDirs := func(t *testing.T) string {
		t.Helper()
		root := setupTestRepo(t)
		for _, sub := range []string{".git", ".git/refs/remotes/origin", ".git/refs/heads"} {
			if err := os.MkdirAll(filepath.Join(root, sub), 0755); err != nil {
				t.Fatal(err)
			}
		}
		return root
	}

	writeLock := func(t *testing.T, path string, age time.Duration) {
		t.Helper()
		if err := os.WriteFile(path, []byte{}, 0644); err != nil {
			t.Fatal(err)
		}
		past := time.Now().Add(-age)
		if err := os.Chtimes(path, past, past); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("removes stale index.lock", func(t *testing.T) {
		root := makeRepoDirs(t)
		lock := filepath.Join(root, ".git", "index.lock")
		writeLock(t, lock, 500*time.Millisecond)

		cleared, err := tryClearStaleLocks(context.Background(), root)
		if err != nil {
			t.Fatal(err)
		}
		if len(cleared) != 1 || cleared[0] != lock {
			t.Errorf("expected to clear %s, got %v", lock, cleared)
		}
		if _, err := os.Stat(lock); !os.IsNotExist(err) {
			t.Errorf("expected lock to be removed, stat err: %v", err)
		}
	})

	t.Run("keeps fresh lock", func(t *testing.T) {
		root := makeRepoDirs(t)
		lock := filepath.Join(root, ".git", "index.lock")
		writeLock(t, lock, 0) // brand new

		cleared, err := tryClearStaleLocks(context.Background(), root)
		if err != nil {
			t.Fatal(err)
		}
		if len(cleared) != 0 {
			t.Errorf("expected no clears for fresh lock, got %v", cleared)
		}
		if _, err := os.Stat(lock); err != nil {
			t.Errorf("fresh lock should still exist: %v", err)
		}
	})

	t.Run("removes stale ref locks under refs/", func(t *testing.T) {
		root := makeRepoDirs(t)
		l1 := filepath.Join(root, ".git", "refs", "remotes", "origin", "main.lock")
		l2 := filepath.Join(root, ".git", "refs", "heads", "feature.lock")
		writeLock(t, l1, 500*time.Millisecond)
		writeLock(t, l2, 500*time.Millisecond)

		cleared, err := tryClearStaleLocks(context.Background(), root)
		if err != nil {
			t.Fatal(err)
		}
		if len(cleared) != 2 {
			t.Errorf("expected 2 clears, got %v", cleared)
		}
	})

	t.Run("no-op when no locks exist", func(t *testing.T) {
		root := makeRepoDirs(t)
		cleared, err := tryClearStaleLocks(context.Background(), root)
		if err != nil {
			t.Fatal(err)
		}
		if len(cleared) != 0 {
			t.Errorf("expected no clears on clean repo, got %v", cleared)
		}
	})
}

func TestRunRetriesAfterStaleLock(t *testing.T) {
	// End-to-end check: a stale .git/index.lock blocks a write op (e.g.
	// `git commit --allow-empty`). With our retry in place, the op should
	// succeed after the stale lock is cleared.
	orig := staleLockThreshold
	staleLockThreshold = 50 * time.Millisecond
	t.Cleanup(func() { staleLockThreshold = orig })

	dir := setupTestRepo(t)
	lock := filepath.Join(dir, ".git", "index.lock")
	if err := os.WriteFile(lock, []byte{}, 0644); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-500 * time.Millisecond)
	if err := os.Chtimes(lock, past, past); err != nil {
		t.Fatal(err)
	}

	g := NewExecGit()
	_, err := g.run(context.Background(), dir, "commit", "--allow-empty", "-m", "retry test")
	if err != nil {
		t.Fatalf("expected commit to succeed after stale-lock recovery, got: %v", err)
	}
	if _, err := os.Stat(lock); !os.IsNotExist(err) {
		t.Errorf("expected lock to be gone after recovery, stat err: %v", err)
	}
}

func TestPathBaseName(t *testing.T) {
	tests := []struct {
		name string
		path string
		want string
	}{
		{"simple path", "/foo/bar", "bar"},
		{"trailing slash", "/foo/bar/", "bar"},
		{"single component", "bar", "bar"},
		{"root path child", "/baz", "baz"},
		{"trailing backslash", `C:\foo\bar\`, "bar"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := pathBaseName(tt.path)
			if got != tt.want {
				t.Errorf("pathBaseName(%q) = %q, want %q", tt.path, got, tt.want)
			}
		})
	}
}

func TestBackgroundGitCannotPromptAndTimesOut(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("relies on a POSIX shell as the SSH command")
	}
	dir := setupTestRepo(t)
	report := filepath.Join(t.TempDir(), "report")
	// The fake SSH command records what a prompting program would see, then
	// hangs with a child that inherits Git's output pipes.
	t.Setenv("GIT_SSH_COMMAND", `sh -c 'echo "$GIT_TERMINAL_PROMPT" > "`+report+`"; (: > /dev/tty) 2>/dev/null && echo tty >> "`+report+`"; sleep 30' --`)
	g := NewExecGit()
	if _, err := g.RunCommand(context.Background(), dir, "remote", "add", "origin", "ssh://example.invalid/repo.git"); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := g.Fetch(ctx, dir)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "git fetch timed out") {
		t.Errorf("err = %v, want a timeout", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("fetch returned after %v; the hung SSH child kept it waiting", elapsed)
	}
	got, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(got)) != "0" {
		t.Errorf("SSH saw %q, want GIT_TERMINAL_PROMPT=0 and no controlling terminal", got)
	}
}
