package git

import (
	"context"
	"io"
	"net"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runGitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s: %v", args, out, err)
	}
	return strings.TrimSpace(string(out))
}

// setupTwoRemotes returns a clone with remotes origin and the given second one.
// Its branch "topic" tracks the second remote, and both remotes have since gained
// a commit on that branch.
func setupTwoRemotes(t *testing.T, second string) string {
	t.Helper()
	repo := setupTestRepo(t)
	runGitCmd(t, repo, "switch", "-c", "topic")
	for _, name := range []string{"origin", second} {
		bare := filepath.Join(t.TempDir(), "remote.git")
		runGitCmd(t, repo, "init", "--bare", bare)
		runGitCmd(t, repo, "remote", "add", name, bare)
		runGitCmd(t, repo, "push", name, "topic")
		newer := runGitCmd(t, bare, "-c", "user.name=Test", "-c", "user.email=test@test.com", "commit-tree", "-p", "topic", "-m", "newer", "topic^{tree}")
		runGitCmd(t, bare, "update-ref", "refs/heads/topic", newer)
	}
	runGitCmd(t, repo, "branch", "--set-upstream-to", second+"/topic")
	return repo
}

func trackingRef(t *testing.T, repo, remote string) string {
	t.Helper()
	return runGitCmd(t, repo, "rev-parse", "refs/remotes/"+remote+"/topic")
}

func TestBackgroundFetchUpdatesOnlyTheTrackedRemote(t *testing.T) {
	// "team/fork" is not what fetchRemote guesses, so Git has to be asked.
	for _, second := range []string{"fork", "team/fork"} {
		t.Run(second, func(t *testing.T) {
			ctx := context.Background()
			g := NewExecGit()
			repo := setupTwoRemotes(t, second)
			head := runGitCmd(t, repo, "rev-parse", "HEAD")
			info, err := g.GetRepoInfo(ctx, repo)
			if err != nil || info.Upstream != second+"/topic" {
				t.Fatalf("info = %#v, err = %v; want upstream %s/topic", info, err, second)
			}

			if err := BackgroundFetch(ctx, g, info); err != nil {
				t.Fatal(err)
			}
			if trackingRef(t, repo, second) == head {
				t.Errorf("%s was not fetched", second)
			}
			if trackingRef(t, repo, "origin") != head {
				t.Error("origin was fetched as well")
			}
			if info, err = g.RefreshStatus(ctx, info); err != nil || info.Behind != 1 {
				t.Errorf("behind = %d, err = %v; want 1", info.Behind, err)
			}

			if err := g.FetchRemote(ctx, repo, "origin"); err != nil {
				t.Fatal(err)
			}
			if trackingRef(t, repo, "origin") == head {
				t.Error("explicit fetch of origin did not update it")
			}
		})
	}
}

func TestBackgroundFetchOfLocalUpstream(t *testing.T) {
	for _, upstream := range []string{"base", "feature/base"} {
		t.Run(upstream, func(t *testing.T) {
			ctx := context.Background()
			g := NewExecGit()
			repo := setupTwoRemotes(t, "fork")
			origin := trackingRef(t, repo, "origin")
			runGitCmd(t, repo, "branch", upstream)
			runGitCmd(t, repo, "branch", "--set-upstream-to", upstream)
			info, err := g.GetRepoInfo(ctx, repo)
			if err != nil {
				t.Fatal(err)
			}
			if target, err := resolveRemote(ctx, g, info); err != nil || target.name != "." {
				t.Errorf("target = %+v, err = %v; want the repository itself", target, err)
			}
			if err := BackgroundFetch(ctx, g, info); err != nil {
				t.Fatal(err)
			}
			if trackingRef(t, repo, "origin") != origin {
				t.Error("fetching a local upstream contacted origin")
			}
		})
	}
}

func TestRemoteURL(t *testing.T) {
	ctx := context.Background()
	g := NewExecGit()
	repo := setupTestRepo(t)
	if _, err := g.RemoteURL(ctx, repo, "origin"); err == nil || !strings.Contains(err.Error(), ErrNoSuchRemote.Error()) {
		t.Errorf("err = %v, want ErrNoSuchRemote", err)
	}
	runGitCmd(t, repo, "config", "url.ssh://git@real.example/.insteadOf", "https://alias.example/")
	runGitCmd(t, repo, "config", "url.ssh://git@push.example/.pushInsteadOf", "https://alias.example/")
	runGitCmd(t, repo, "remote", "add", "origin", "https://alias.example/repo.git")
	if url, err := g.RemoteURL(ctx, repo, "origin"); err != nil || url != "ssh://git@real.example/repo.git" {
		t.Errorf("url = %q, err = %v; want the URL that fetch contacts", url, err)
	}
	if _, err := g.RemoteURL(ctx, t.TempDir(), "origin"); err == nil || strings.Contains(err.Error(), ErrNoSuchRemote.Error()) {
		t.Errorf("err = %v outside a repository, want another error than ErrNoSuchRemote", err)
	}
}

// silentServer accepts connections and never answers. The returned channel
// receives once per connection that the client has closed again.
func silentServer(t *testing.T) (addr string, closed <-chan struct{}) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	done := make(chan struct{}, 16)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				_, _ = io.Copy(io.Discard, conn)
				_ = conn.Close()
				done <- struct{}{}
			}()
		}
	}()
	return listener.Addr().String(), done
}

// expectDisconnect proves that the Git process holding the connection is gone.
func expectDisconnect(t *testing.T, closed <-chan struct{}) {
	t.Helper()
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Error("the connection is still open, so Git is still running")
	}
}

func TestBackgroundCallsAbandonSilentServer(t *testing.T) {
	for _, scheme := range []string{"http", "git"} {
		t.Run(scheme, func(t *testing.T) {
			shortenRemoteTimeouts(t, time.Second)
			ctx := context.Background()
			g := NewExecGit()
			addr, closed := silentServer(t)
			repo := setupTestRepo(t)
			runGitCmd(t, repo, "remote", "add", "origin", scheme+"://"+addr+"/repo")

			err := BackgroundFetch(ctx, g, RepoInfo{Path: repo})
			if err == nil || err.Error() != "fetch from origin timed out after 1s" {
				t.Errorf("fetch error = %v, want the timeout", err)
			}
			expectDisconnect(t, closed)

			_, err = boundedDefaultBranchQuery(ctx, g, repo)
			if err == nil || err.Error() != "default branch query to origin timed out after 1s" {
				t.Errorf("query error = %v, want the timeout", err)
			}
			expectDisconnect(t, closed)
		})
	}
}

func TestBackgroundCallsAbandonStalledHTTP(t *testing.T) {
	old := stallOptions
	stallOptions = []string{"-c", "http.lowSpeedLimit=1000", "-c", "http.lowSpeedTime=1"}
	t.Cleanup(func() { stallOptions = old })
	ctx := context.Background()
	g := NewExecGit()
	addr, closed := silentServer(t)
	repo := setupTestRepo(t)
	runGitCmd(t, repo, "remote", "add", "origin", "http://"+addr+"/repo")

	_, queryErr := g.GetRemoteDefaultBranch(ctx, repo)
	for name, err := range map[string]error{"fetch": g.FetchRemote(ctx, repo, "origin"), "query": queryErr} {
		if err == nil || !strings.Contains(err.Error(), "too slow") {
			t.Errorf("%s error = %v, want Git to report the stall", name, err)
		}
		expectDisconnect(t, closed)
	}
}
