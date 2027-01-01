//go:build !windows

package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"
)

// externalDiffRepo has one change whose diff is printed by a shell script. The
// script first records the process IDs of git and itself in the returned file.
func externalDiffRepo(t *testing.T, body string) (r diffRepo, change ChangeInfo, pidFile string) {
	t.Helper()
	r = newDiffRepo(t)
	r.write("file.txt", "before\n")
	r.commitAll()
	r.write("file.txt", "after\n")
	pidFile = filepath.Join(t.TempDir(), "pids")
	script := filepath.Join(t.TempDir(), "external-diff")
	content := fmt.Sprintf("#!/bin/sh\necho \"$PPID $$\" > '%s.tmp'\nmv '%s.tmp' '%s'\n%s\n", pidFile, pidFile, pidFile, body)
	if err := os.WriteFile(script, []byte(content), 0755); err != nil {
		t.Fatal(err)
	}
	r.git("config", "diff.external", script)
	return r, r.change("file.txt"), pidFile
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
	}
}

func assertProcessesGone(t *testing.T, pidFile string) {
	t.Helper()
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	var gitPID, scriptPID int
	if _, err := fmt.Sscan(string(data), &gitPID, &scriptPID); err != nil {
		t.Fatalf("process IDs %q: %v", data, err)
	}
	// Signal 0 also finds zombies, so this covers reaping. The script is
	// reaped by init, which may take a moment.
	if err := syscall.Kill(gitPID, 0); err != syscall.ESRCH {
		t.Errorf("git is still there: %v", err)
	}
	eventually(t, "the external diff is gone", func() bool { return syscall.Kill(scriptPID, 0) == syscall.ESRCH })
}

// The output never ends, so the diff returns only if git is stopped.
func TestTruncationStopsEndlessDiff(t *testing.T) {
	for name, tt := range map[string]struct {
		body string
		want DiffLimit
	}{
		"lines":    {"exec yes", DiffLimitLines},
		"one line": {"exec cat /dev/zero", DiffLimitBytes},
		// A closed pipe alone would not end a child that stops writing.
		"silent after the limit": {"yes | head -n 30000; exec sleep 60", DiffLimitLines},
	} {
		t.Run(name, func(t *testing.T) {
			r, change, pidFile := externalDiffRepo(t, tt.body)
			goroutines := runtime.NumGoroutine()
			start := time.Now()
			diff, err := r.g.GetFileDiff(context.Background(), r.dir, change)
			if err != nil || diff.StoppedAt != tt.want {
				t.Errorf("StoppedAt = %v, err = %v; want %v", diff.StoppedAt, err, tt.want)
			}
			if elapsed := time.Since(start); elapsed > 10*time.Second {
				t.Errorf("took %v", elapsed)
			}
			assertProcessesGone(t, pidFile)
			eventually(t, "goroutines have ended", func() bool { return runtime.NumGoroutine() <= goroutines })
		})
	}
}

func TestDiffCancelledWhileReading(t *testing.T) {
	r, change, pidFile := externalDiffRepo(t, "echo partial; exec sleep 60")
	for name, read := range map[string]func(context.Context) (Diff, error){
		"file":   func(ctx context.Context) (Diff, error) { return r.g.GetFileDiff(ctx, r.dir, change) },
		"staged": func(ctx context.Context) (Diff, error) { return r.g.GetStagedDiff(ctx, r.dir) },
	} {
		t.Run(name, func(t *testing.T) {
			r.git("add", "file.txt")
			_ = os.Remove(pidFile)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := read(ctx)
				done <- err
			}()
			eventually(t, "the diff has started", func() bool { _, err := os.Stat(pidFile); return err == nil })
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Errorf("err = %v, want context.Canceled", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("cancelled diff kept running")
			}
			assertProcessesGone(t, pidFile)
		})
	}
}
