package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// stubLockHolder replaces lsof with a fixed answer per lock file base name.
func stubLockHolder(t *testing.T, holders map[string]LockHolder) {
	t.Helper()
	orig := lockHolder
	lockHolder = func(_ context.Context, path string) LockHolder { return holders[filepath.Base(path)] }
	t.Cleanup(func() { lockHolder = orig })
}

// writeLock creates an hour-old file, far beyond any staleness threshold.
func writeLock(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0644); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
}

func exists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return err == nil
}

func mustFindLocks(t *testing.T, repo string) []LockFile {
	t.Helper()
	locks, err := FindLocks(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	return locks
}

func lockNames(locks []LockFile) []string {
	var names []string
	for _, l := range locks {
		names = append(names, filepath.ToSlash(l.Name))
	}
	slices.Sort(names)
	return names
}

func TestLockErrorIsReturnedAndKeepsTheLock(t *testing.T) {
	stubLockHolder(t, map[string]LockHolder{"index.lock": LockHolderNone})
	dir := setupTestRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "file"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	g := NewExecGit()
	ctx := context.Background()
	for _, tc := range []struct {
		lock string
		args []string
	}{
		{"index.lock", []string{"add", "file"}},
		{"config.lock", []string{"config", "user.name", "Other"}},
		{"refs/heads/topic.lock", []string{"branch", "topic"}},
	} {
		lock := filepath.Join(dir, ".git", filepath.FromSlash(tc.lock))
		writeLock(t, lock)
		_, err := g.RunCommand(ctx, dir, tc.args...)
		if err == nil {
			t.Errorf("git %v succeeded despite %s", tc.args, tc.lock)
		} else if !LooksLikeLockError(err.Error()) {
			t.Errorf("git %v error is not recognised as a lock error: %v", tc.args, err)
		}
		if !exists(t, lock) {
			t.Errorf("git %v removed %s", tc.args, tc.lock)
		}
	}
}

func TestLooksLikeLockError(t *testing.T) {
	tests := []struct {
		stderr string
		want   bool
	}{
		{"fatal: Unable to create '/foo/.git/index.lock': File exists.", true},
		{"Another git process seems to be running in this repository", true},
		{"error: could not lock config file .git/config: File exists", true},
		{"error: cannot lock ref 'refs/heads/main': Unable to create '/foo/.git/refs/heads/main.lock': File exists.", true},
		{"fatal: Unable to create '/foo/.git/index.lock': Permission denied", false},
		{"error: could not lock config file .git/config: Permission denied", false},
		{"error: cannot lock ref 'refs/heads/main': is at 1111111 but expected 2222222", false},
		{"error: cannot lock ref 'refs/heads/a/b': 'refs/heads/a' exists; cannot create 'refs/heads/a/b'", false},
		{"fatal: not a git repository", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := LooksLikeLockError(tt.stderr); got != tt.want {
			t.Errorf("LooksLikeLockError(%q) = %v, want %v", tt.stderr, got, tt.want)
		}
	}
}

var supportedLocks = []string{
	"HEAD.lock", "config.lock", "index.lock", "packed-refs.lock",
	"refs/heads/deep/er/topic.lock", "refs/heads/main.lock",
	"refs/remotes/origin/main.lock", "refs/stash.lock", "shallow.lock",
}

func TestFindLocks(t *testing.T) {
	stubLockHolder(t, map[string]LockHolder{"index.lock": LockHolderLive, "HEAD.lock": LockHolderNone})
	dir := setupTestRepo(t)
	if locks := mustFindLocks(t, dir); len(locks) != 0 {
		t.Fatalf("clean repo has locks: %v", lockNames(locks))
	}

	for _, name := range supportedLocks {
		writeLock(t, filepath.Join(dir, ".git", filepath.FromSlash(name)))
	}
	// None of these is a lock file Fossor knows.
	for _, name := range []string{"foo.lock", "index.lock", "refs/heads/x.lock", ".git/foo.lock", ".git/hooks/index.lock", ".git/refs/heads/lock"} {
		writeLock(t, filepath.Join(dir, filepath.FromSlash(name)))
	}
	if err := os.MkdirAll(filepath.Join(dir, ".git", "refs", "heads", "dir.lock"), 0755); err != nil {
		t.Fatal(err)
	}

	locks := mustFindLocks(t, dir)
	if got := lockNames(locks); !slices.Equal(got, supportedLocks) {
		t.Fatalf("found %v, want %v", got, supportedLocks)
	}
	for _, l := range locks {
		want := map[string]LockHolder{"index.lock": LockHolderLive, "HEAD.lock": LockHolderNone}[l.Name]
		if l.Holder != want || time.Since(l.ModTime) < time.Hour {
			t.Errorf("%s: holder = %v, modified %v", l.Name, l.Holder, l.ModTime)
		}
	}
}

func TestFindLocksInLinkedWorktree(t *testing.T) {
	stubLockHolder(t, nil)
	primary := setupTestRepo(t)
	linked := filepath.Join(t.TempDir(), "linked")
	if _, err := NewExecGit().RunCommand(context.Background(), primary, "worktree", "add", "-b", "feature", linked); err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, name := range supportedLocks {
		want = append(want, name, "worktrees/linked/"+name)
	}
	slices.Sort(want)
	for _, name := range want {
		writeLock(t, filepath.Join(primary, ".git", filepath.FromSlash(name)))
	}

	if got := lockNames(mustFindLocks(t, linked)); !slices.Equal(got, want) {
		t.Errorf("linked worktree: found %v, want %v", got, want)
	}
	// The primary worktree does not own the linked one's private locks.
	if got := lockNames(mustFindLocks(t, primary)); !slices.Equal(got, supportedLocks) {
		t.Errorf("primary worktree: found %v, want %v", got, supportedLocks)
	}
}

func TestFindLocksErrors(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := FindLocks(ctx, setupTestRepo(t)); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled scan: err = %v", err)
	}
	if _, err := FindLocks(context.Background(), t.TempDir()); err == nil {
		t.Error("scan outside a repository succeeded")
	}
}

func TestRemoveLocksReportsEachFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("FOSSOR_DEBUG", "1")
	holders := map[string]LockHolder{"config.lock": LockHolderLive, "HEAD.lock": LockHolderNone}
	stubLockHolder(t, holders)
	dir := setupTestRepo(t)
	path := func(name string) string { return filepath.Join(dir, ".git", filepath.FromSlash(name)) }
	want := map[string]error{
		"index.lock":            nil, // holder unknown
		"HEAD.lock":             nil,
		"config.lock":           ErrLockHeld, // held during the scan only
		"shallow.lock":          ErrLockHeld, // held since the scan
		"packed-refs.lock":      ErrLockGone,
		"refs/heads/touch.lock": ErrLockChanged,
		"refs/heads/grown.lock": ErrLockChanged,
		"refs/heads/fresh.lock": ErrLockChanged,
	}
	for name := range want {
		writeLock(t, path(name))
	}
	locks := mustFindLocks(t, dir)

	holders["config.lock"], holders["shallow.lock"] = LockHolderNone, LockHolderLive
	if err := os.Remove(path("packed-refs.lock")); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := os.Chtimes(path("refs/heads/touch.lock"), now, now); err != nil {
		t.Fatal(err)
	}
	for _, l := range locks {
		if filepath.Base(l.Path) == "grown.lock" {
			if err := os.WriteFile(l.Path, []byte("x"), 0644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(l.Path, l.ModTime, l.ModTime); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Another Git process replaced the lock after the scan.
	if err := os.Remove(path("refs/heads/fresh.lock")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path("refs/heads/fresh.lock"), nil, 0644); err != nil {
		t.Fatal(err)
	}

	results := RemoveLocks(context.Background(), dir, locks)
	if len(results) != len(want) {
		t.Fatalf("%d results for %d locks", len(results), len(want))
	}
	for _, r := range results {
		name := filepath.ToSlash(r.Lock.Name)
		if !errors.Is(r.Err, want[name]) {
			t.Errorf("%s: err = %v, want %v", name, r.Err, want[name])
		}
		if gone := r.Err == nil || r.Err == ErrLockGone; exists(t, r.Lock.Path) == gone {
			t.Errorf("%s: err = %v but exists = %v", name, r.Err, !gone)
		}
	}

	if runtime.GOOS == "windows" {
		return // the home directory is not taken from HOME
	}
	log, err := os.ReadFile(filepath.Join(home, ".cache", "fossor", "debug.log"))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(log), "stale-lock cleared"); n != 2 || !strings.Contains(string(log), "index.lock age=1h") {
		t.Errorf("debug log = %q, want one line per removed lock", log)
	}
}

func TestRemoveLocksHonorsCanceledContext(t *testing.T) {
	stubLockHolder(t, nil)
	dir := setupTestRepo(t)
	writeLock(t, filepath.Join(dir, ".git", "index.lock"))
	locks := mustFindLocks(t, dir)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	results := RemoveLocks(ctx, dir, locks)
	if len(results) != 1 || !errors.Is(results[0].Err, context.Canceled) || !exists(t, locks[0].Path) {
		t.Fatalf("results = %v", results)
	}
}

func TestLsofHolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as lsof")
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	for _, tc := range []struct {
		name, script string
		want         LockHolder
	}{
		{"missing", "", LockHolderUnknown},
		{"holder", "echo 42", LockHolderLive},
		{"no holder", "exit 1", LockHolderNone},
		{"failure", "echo broken >&2; exit 1", LockHolderUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.script != "" {
				if err := os.WriteFile(filepath.Join(dir, "lsof"), []byte("#!"+sh+"\n"+tc.script+"\n"), 0755); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("PATH", dir)
			if got := lsofHolder(context.Background(), "/some/index.lock"); got != tc.want {
				t.Errorf("holder = %v, want %v", got, tc.want)
			}
		})
	}
}
