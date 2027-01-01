package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// diffRepo is a repository driven through real git for GetFileDiff tests.
type diffRepo struct {
	t   *testing.T
	dir string
	g   *ExecGit
}

func newDiffRepo(t *testing.T) diffRepo {
	return diffRepo{t: t, dir: setupTestRepo(t), g: NewExecGit()}
}

func newUnbornRepo(t *testing.T, initArgs ...string) diffRepo {
	t.Helper()
	r := diffRepo{t: t, dir: t.TempDir(), g: NewExecGit()}
	r.git(append([]string{"init"}, initArgs...)...)
	return r
}

func (r diffRepo) git(args ...string) string {
	r.t.Helper()
	out, err := r.g.RunCommand(context.Background(), r.dir, args...)
	if err != nil {
		r.t.Fatalf("git %v: %v", args, err)
	}
	return out
}

func (r diffRepo) write(name, content string) {
	r.t.Helper()
	full := filepath.Join(r.dir, name)
	if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0644); err != nil {
		r.t.Fatal(err)
	}
}

func (r diffRepo) commitAll() {
	r.t.Helper()
	r.git("add", "-A")
	r.git("commit", "-m", "fixture")
}

// change returns the entry git status reports for name.
func (r diffRepo) change(name string) ChangeInfo {
	r.t.Helper()
	changes, err := r.g.GetChanges(context.Background(), r.dir)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, c := range changes {
		if c.DestinationPath == name {
			return c
		}
	}
	r.t.Fatalf("no change for %q in %#v", name, changes)
	return ChangeInfo{}
}

func (r diffRepo) diff(c ChangeInfo) string {
	r.t.Helper()
	diff, err := r.g.GetFileDiff(context.Background(), r.dir, c)
	if err != nil {
		r.t.Fatalf("GetFileDiff(%#v): %v", c, err)
	}
	if diff.Truncated() {
		r.t.Errorf("GetFileDiff(%#v) was truncated", c)
	}
	return diff.Text
}

func (r diffRepo) expect(name string, want ...string) string {
	r.t.Helper()
	diff := r.diff(r.change(name))
	for _, w := range want {
		if !strings.Contains(diff, w) {
			r.t.Errorf("diff of %q = %q, want it to contain %q", name, diff, w)
		}
	}
	return diff
}

func TestGetFileDiffModifiedKeepsRawOutput(t *testing.T) {
	r := newDiffRepo(t)
	r.write("file.txt", "before\n")
	r.commitAll()
	r.write("file.txt", "staged\n")
	r.git("add", "file.txt")
	r.write("file.txt", "after  \n")
	if diff := r.expect("file.txt", "-before\n"); !strings.HasSuffix(diff, "+after  \n") {
		t.Errorf("diff = %q, want untrimmed working-tree content", diff)
	}
}

func TestGetFileDiffDeleted(t *testing.T) {
	r := newDiffRepo(t)
	r.write("unstaged.txt", "gone one\n")
	r.write("staged.txt", "gone two\n")
	r.commitAll()
	if err := os.Remove(filepath.Join(r.dir, "unstaged.txt")); err != nil {
		t.Fatal(err)
	}
	r.git("rm", "staged.txt")
	r.expect("unstaged.txt", "deleted file mode", "-gone one")
	r.expect("staged.txt", "deleted file mode", "-gone two")
}

func TestGetFileDiffRename(t *testing.T) {
	r := newDiffRepo(t)
	r.write("old.txt", "one\ntwo\nthree\nfour\nfive\n")
	r.commitAll()
	r.git("mv", "old.txt", "new.txt")
	if diff := r.expect("new.txt", "rename from old.txt", "rename to new.txt"); strings.Contains(diff, "+one") {
		t.Errorf("pure rename = %q, want no content changes", diff)
	}

	r.write("new.txt", "one\ntwo\nthree\nfour\nfive\nsix\n")
	if diff := r.expect("new.txt", "rename from old.txt", "+six"); strings.Contains(diff, "+one") {
		t.Errorf("edited rename = %q, want only the edit", diff)
	}
}

func TestGetFileDiffTrackedWithoutDifferencesIsEmpty(t *testing.T) {
	r := newDiffRepo(t)
	r.write("file.txt", "original\n")
	r.commitAll()
	r.write("file.txt", "staged\n")
	r.git("add", "file.txt")
	r.write("file.txt", "original\n")
	if diff := r.diff(r.change("file.txt")); diff != "" {
		t.Errorf("diff = %q, want empty: the working tree matches HEAD", diff)
	}

	// Staged, then removed from the working tree before any commit.
	r.write("brief.txt", "brief\n")
	r.git("add", "brief.txt")
	if err := os.Remove(filepath.Join(r.dir, "brief.txt")); err != nil {
		t.Fatal(err)
	}
	if diff := r.diff(r.change("brief.txt")); diff != "" {
		t.Errorf("diff = %q, want empty", diff)
	}
}

func TestGetFileDiffSpecialNames(t *testing.T) {
	names := []string{"with space.txt", "żółć-日本.txt", "-", "--stat"}
	if runtime.GOOS != "windows" {
		names = append(names, "*.go", "wh?t.txt", "[ab].txt", ":(top)x", ":!x", `back\slash`, "new\nline")
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			r := newDiffRepo(t)
			// Each of these would match if the name were treated as a pattern.
			decoys := []string{"main.go", "what.txt", "a.txt", "x"}
			for _, decoy := range decoys {
				r.write(decoy, "base\n")
			}
			r.commitAll()
			for _, decoy := range decoys {
				r.write(decoy, "decoy\n")
			}

			r.write(name, "untracked content\n")
			r.expect(name, "+untracked content")

			r.git("--literal-pathspecs", "add", "--", name)
			r.git("commit", "-m", "track")
			r.write(name, "tracked content\n")
			diff := r.expect(name, "-untracked content", "+tracked content")
			if strings.Contains(diff, "decoy") {
				t.Errorf("diff = %q, want only %q", diff, name)
			}
		})
	}
}

func TestGetFileDiffUntracked(t *testing.T) {
	r := newDiffRepo(t)
	r.write("dir/new.txt", "fresh\n")
	r.write("empty.txt", "")
	r.expect("dir/new.txt", "new file mode", "+fresh")
	r.expect("empty.txt", "new file mode")

	// Removed from the index but kept on disk: listed as deleted and untracked.
	r.write("kept.txt", "kept\n")
	r.git("add", "kept.txt")
	r.git("commit", "-m", "kept")
	r.git("rm", "--cached", "kept.txt")
	if diff := r.diff(ChangeInfo{Staged: '?', Unstaged: '?', DestinationPath: "kept.txt"}); !strings.Contains(diff, "+kept") {
		t.Errorf("diff = %q, want the untracked content", diff)
	}
}

func TestGetFileDiffUntrackedDirectoryEntryIsEmpty(t *testing.T) {
	r := newDiffRepo(t)
	r.git("init", "nested")
	r.write("nested/file.txt", "inner\n")
	if diff := r.diff(r.change("nested/")); diff != "" {
		t.Errorf("nested repository diff = %q, want empty", diff)
	}

	if err := os.Symlink("nested", filepath.Join(r.dir, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if diff := r.diff(r.change("link")); diff != "" {
		t.Errorf("directory symlink diff = %q, want empty", diff)
	}
}

func TestGetFileDiffBinary(t *testing.T) {
	r := newDiffRepo(t)
	r.write("tracked.bin", "\x00\x01")
	r.commitAll()
	r.write("tracked.bin", "\x00\x02")
	r.write("untracked.bin", "\x00\x03")
	r.expect("tracked.bin", "Binary files", "differ")
	r.expect("untracked.bin", "Binary files", "differ")
}

func TestGetFileDiffBeforeFirstCommit(t *testing.T) {
	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			if format == "sha256" {
				if _, err := NewExecGit().RunCommand(context.Background(), t.TempDir(), "init", "--object-format=sha256"); err != nil {
					t.Skip("git without sha256 support")
				}
			}
			var args []string
			if format == "sha256" {
				args = append(args, "--object-format=sha256")
			}
			r := newUnbornRepo(t, args...)
			r.write("staged.txt", "staged line\n")
			r.git("add", "staged.txt")
			r.write("staged.txt", "staged line\nlater line\n")
			r.write("untracked.txt", "loose line\n")
			r.expect("staged.txt", "new file mode", "+staged line", "+later line")
			r.expect("untracked.txt", "new file mode", "+loose line")
		})
	}
}

func TestGetFileDiffReportsFailures(t *testing.T) {
	r := newDiffRepo(t)
	r.write("file.txt", "x\n")
	r.commitAll()

	// git diff --no-index also exits with status 1 when it cannot read a path.
	diff, err := r.g.GetFileDiff(context.Background(), r.dir, ChangeInfo{Staged: '?', Unstaged: '?', DestinationPath: "missing.txt"})
	if err == nil || !strings.Contains(err.Error(), "missing.txt") || diff != (Diff{}) {
		t.Errorf("missing untracked file: diff = %+v, err = %v", diff, err)
	}

	if err := os.WriteFile(filepath.Join(r.dir, ".git", "index"), []byte("garbage"), 0644); err != nil {
		t.Fatal(err)
	}
	diff, err = r.g.GetFileDiff(context.Background(), r.dir, ChangeInfo{Unstaged: 'M', DestinationPath: "file.txt"})
	if err == nil || !strings.Contains(err.Error(), "index") || diff != (Diff{}) {
		t.Errorf("corrupt index: diff = %+v, err = %v", diff, err)
	}
}

func TestGetFileDiffCancelled(t *testing.T) {
	r := newDiffRepo(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, c := range []ChangeInfo{
		{Unstaged: 'M', DestinationPath: "file.txt"},
		{Staged: '?', Unstaged: '?', DestinationPath: "file.txt"},
	} {
		if _, err := r.g.GetFileDiff(ctx, r.dir, c); !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v, want context.Canceled", err)
		}
	}
}

// A process killed midway must report the cancellation, not just its signal.
func TestGetFileDiffCancelledWhileRunning(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as the external diff")
	}
	r := newDiffRepo(t)
	r.write("file.txt", "before\n")
	r.commitAll()
	r.write("file.txt", "after\n")
	started := filepath.Join(t.TempDir(), "started")
	script := filepath.Join(t.TempDir(), "slow-diff")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n: > '"+started+"'\nexec sleep 30\n"), 0755); err != nil {
		t.Fatal(err)
	}
	r.git("config", "diff.external", script)
	c := r.change("file.txt")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := r.g.GetFileDiff(ctx, r.dir, c)
		done <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("diff did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v, want context.Canceled", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("cancelled diff kept running")
	}
}
