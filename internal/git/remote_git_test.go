package git

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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
