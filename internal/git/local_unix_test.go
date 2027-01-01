//go:build !windows

package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// hangingHookRepo has a post-checkout hook that records its process ID and
// whether it has a terminal, runs body, and then sleeps.
func hangingHookRepo(t *testing.T, body string) (r diffRepo, pid func() int) {
	t.Helper()
	r = newDiffRepo(t)
	r.git("branch", "side")
	pidFile := filepath.Join(t.TempDir(), "pid")
	hook := "#!/bin/sh\n" + body + "\necho $$ > '" + pidFile + ".tmp'\nmv '" + pidFile + ".tmp' '" + pidFile + "'\nwhile :; do sleep 0.1; done\n"
	if err := os.MkdirAll(filepath.Join(r.dir, ".git", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.dir, ".git", "hooks", "post-checkout"), []byte(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	return r, func() int {
		var data []byte
		eventually(t, "the hook runs", func() bool {
			var err error
			data, err = os.ReadFile(pidFile)
			return err == nil
		})
		n, err := strconv.Atoi(strings.TrimSpace(string(data)))
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
}

func TestRunLocalEndsHungHook(t *testing.T) {
	for name, body := range map[string]string{"obedient": "", "ignores SIGTERM": "trap '' TERM"} {
		t.Run(name+"/cancel", func(t *testing.T) {
			r, pid := hangingHookRepo(t, body)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := r.g.RunLocal(ctx, r.dir, "switch", "--", "side")
				done <- err
			}()
			hook := pid()
			cancel()
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Errorf("err = %v", err)
			}
			eventually(t, "the hook is gone", func() bool { return syscall.Kill(hook, 0) == syscall.ESRCH })
		})
	}
	t.Run("timeout", func(t *testing.T) {
		r, pid := hangingHookRepo(t, "")
		_, err := runLocal(context.Background(), 2*time.Second, r.dir, "switch", "--", "side")
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "git switch stopped after 2s") {
			t.Errorf("err = %v", err)
		}
		hook := pid()
		eventually(t, "the hook is gone", func() bool { return syscall.Kill(hook, 0) == syscall.ESRCH })
	})
}

func TestRunLocalHasNoTerminal(t *testing.T) {
	r := newDiffRepo(t)
	r.git("config", "alias.probe", `!if (: < /dev/tty) 2>/dev/null; then echo tty; fi; echo "prompt=$GIT_TERMINAL_PROMPT"; wc -c`)
	out, err := r.g.RunLocal(context.Background(), r.dir, "probe")
	if err != nil || strings.Join(strings.Fields(out.Stdout), " ") != "prompt=0 0" {
		t.Errorf("probe = %q, %v", out.Stdout, err)
	}
}
