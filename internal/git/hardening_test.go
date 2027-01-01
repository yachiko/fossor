package git

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// markerScript returns a script that only creates the returned marker file.
func markerScript(t *testing.T) (script, marker string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("relies on a POSIX shell script")
	}
	dir := t.TempDir()
	script = filepath.Join(dir, "script.sh")
	marker = filepath.Join(dir, "marker")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n: > '"+marker+"'\nexit 1\n"), 0755); err != nil {
		t.Fatal(err)
	}
	return script, marker
}

func setRepoConfig(t *testing.T, dir, key, value string) {
	t.Helper()
	if out, err := exec.Command("git", "-C", dir, "config", key, value).CombinedOutput(); err != nil {
		t.Fatalf("git config %s: %s: %v", key, out, err)
	}
}

func markerExists(t *testing.T, marker string) bool {
	t.Helper()
	_, err := os.Stat(marker)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil
}

// requireUnhardenedRuns proves that plain Git runs the script for args, so a
// missing marker afterwards is due to the hardening. It removes the marker.
func requireUnhardenedRuns(t *testing.T, dir, marker string, args ...string) {
	t.Helper()
	// The script fails on purpose, so Git's own exit status does not matter.
	out, _ := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if !markerExists(t, marker) {
		t.Skipf("installed git does not run the configured command for %v: %s", args, out)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
}

func TestStatusIgnoresRepositoryFsmonitor(t *testing.T) {
	script, marker := markerScript(t)
	dir := setupTestRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "new.txt"), []byte("new\n"), 0644); err != nil {
		t.Fatal(err)
	}
	setRepoConfig(t, dir, "core.fsmonitor", script)
	requireUnhardenedRuns(t, dir, marker, "--no-optional-locks", "status", "--porcelain=v2", "--branch")
	requireUnhardenedRuns(t, dir, marker, "--no-optional-locks", "status", "--porcelain=v1", "-z", "-uall")

	g := NewExecGit()
	ctx := context.Background()
	info, err := g.GetRepoInfo(ctx, dir)
	if err != nil || info.Error != nil {
		t.Fatalf("GetRepoInfo: %v, %v", err, info.Error)
	}
	if info.Changes != 1 {
		t.Errorf("GetRepoInfo changes = %d, want 1", info.Changes)
	}
	if markerExists(t, marker) {
		t.Fatal("GetRepoInfo ran the repository's core.fsmonitor command")
	}
	if info, err = g.RefreshStatus(ctx, info); err != nil || info.Error != nil {
		t.Fatalf("RefreshStatus: %v, %v", err, info.Error)
	}
	if markerExists(t, marker) {
		t.Fatal("RefreshStatus ran the repository's core.fsmonitor command")
	}
	changes, err := g.GetChanges(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 {
		t.Errorf("GetChanges = %v, want one change", changes)
	}
	if markerExists(t, marker) {
		t.Fatal("GetChanges ran the repository's core.fsmonitor command")
	}
}

func TestRemoteCallsRefuseExtTransport(t *testing.T) {
	script, marker := markerScript(t)
	dir := setupTestRepo(t)
	setRepoConfig(t, dir, "remote.origin.url", "ext::"+script)
	setRepoConfig(t, dir, "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*")
	// Git refuses ext by default, but the same repository config can allow it.
	setRepoConfig(t, dir, "protocol.ext.allow", "always")
	// An inherited allow list would take precedence over all config.
	t.Setenv("GIT_ALLOW_PROTOCOL", "")
	if err := os.Unsetenv("GIT_ALLOW_PROTOCOL"); err != nil {
		t.Fatal(err)
	}
	requireUnhardenedRuns(t, dir, marker, "fetch", "--prune")
	requireUnhardenedRuns(t, dir, marker, "ls-remote", "--symref", "origin", "HEAD")

	g := NewExecGit()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for name, call := range map[string]func() error{
		"Fetch": func() error { return g.Fetch(ctx, dir) },
		"GetRemoteDefaultBranch": func() error {
			_, err := g.GetRemoteDefaultBranch(ctx, dir)
			return err
		},
	} {
		err := call()
		if err == nil || !strings.Contains(err.Error(), "ext") || !strings.Contains(err.Error(), "not allowed") {
			t.Errorf("%s error = %v, want the ext transport to be refused", name, err)
		}
		if markerExists(t, marker) {
			t.Fatalf("%s ran the command in the repository's ext remote URL", name)
		}
	}
}

// Git applies inherited -c options before those on the command line, so the
// hardening wins although these variables are passed on.
func TestHardeningOverridesInheritedConfig(t *testing.T) {
	script, marker := markerScript(t)
	dir := setupTestRepo(t)
	setRepoConfig(t, dir, "remote.origin.url", "ext::"+script)
	t.Setenv("GIT_ALLOW_PROTOCOL", "")
	if err := os.Unsetenv("GIT_ALLOW_PROTOCOL"); err != nil {
		t.Fatal(err)
	}
	for name, env := range map[string]map[string]string{
		"GIT_CONFIG_COUNT": {
			"GIT_CONFIG_COUNT": "2",
			"GIT_CONFIG_KEY_0": "core.fsmonitor", "GIT_CONFIG_VALUE_0": script,
			"GIT_CONFIG_KEY_1": "protocol.ext.allow", "GIT_CONFIG_VALUE_1": "always",
		},
		"GIT_CONFIG_PARAMETERS": {
			"GIT_CONFIG_PARAMETERS": "'core.fsmonitor=" + script + "' 'protocol.ext.allow=always'",
		},
	} {
		t.Run(name, func(t *testing.T) {
			for key, value := range env {
				t.Setenv(key, value)
			}
			for _, args := range [][]string{{"status"}, {"ls-remote", "origin"}} {
				// Command has no hardening: it proves that the variables take effect.
				out, _ := Command(dir, args...).CombinedOutput()
				if !markerExists(t, marker) {
					t.Fatalf("git %v did not run the inherited command: %s", args, out)
				}
				if err := os.Remove(marker); err != nil {
					t.Fatal(err)
				}
				_, _ = NewExecGit().RunCommand(context.Background(), dir, args...)
				if markerExists(t, marker) {
					t.Errorf("background git %v ran the inherited command", args)
				}
			}
		})
	}
}
