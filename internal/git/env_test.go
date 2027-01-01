package git

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yachiko/fossor/internal/gittest"
)

// newEnvRepo returns a repository with a branch, a stash and a modified file.
func newEnvRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	gittest.Init(t, dir)
	file := filepath.Join(dir, "own.txt")
	for _, content := range []string{"committed\n", "stashed\n", "modified\n"} {
		if err := os.WriteFile(file, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
		switch content {
		case "committed\n":
			gittest.Run(t, dir, "add", "own.txt")
			gittest.Run(t, dir, "commit", "-m", "add own.txt")
		case "stashed\n":
			gittest.Run(t, dir, "stash", "push", "-m", "own stash")
		}
	}
	gittest.Run(t, dir, "branch", "own-branch")
	return dir
}

// useRepo runs Fossor's read and write paths against the result of newEnvRepo.
func useRepo(t *testing.T, repo string) {
	t.Helper()
	g := NewExecGit()
	ctx := context.Background()

	info, err := g.GetRepoInfo(ctx, repo)
	if err != nil || info.Error != nil || info.Changes != 1 {
		t.Errorf("GetRepoInfo = %+v, %v; want one change", info, err)
	}
	if want := filepath.Join(repo, ".git"); !sameFile(t, info.CommonGitDir, want) {
		t.Errorf("CommonGitDir = %q, want %q", info.CommonGitDir, want)
	}
	changes, err := g.GetChanges(ctx, repo)
	if err != nil || len(changes) != 1 || changes[0].DestinationPath != "own.txt" {
		t.Errorf("GetChanges = %+v, %v; want own.txt", changes, err)
	}
	stashes, err := g.GetStashes(ctx, repo)
	if err != nil || len(stashes) != 1 || !strings.Contains(stashes[0].Message, "own stash") {
		t.Errorf("GetStashes = %+v, %v; want own stash", stashes, err)
	}
	if diff, err := g.GetFileDiff(ctx, repo, "own.txt", false); err != nil || !strings.Contains(diff, "+modified") {
		t.Errorf("GetFileDiff = %q, %v; want the modification", diff, err)
	}
	branches, err := g.GetBranches(ctx, repo, info.Branch)
	if err != nil || len(branches) != 2 || (branches[0].Name != "own-branch" && branches[1].Name != "own-branch") {
		t.Errorf("GetBranches = %+v, %v; want own-branch", branches, err)
	}

	if _, err := g.RunCommand(ctx, repo, "add", "own.txt"); err != nil {
		t.Errorf("background add: %v", err)
	}
	if got := gittest.Run(t, repo, "diff", "--cached", "--name-only"); got != "own.txt" {
		t.Errorf("staged by the background add: %q, want own.txt", got)
	}
	if _, err := g.RunCommand(ctx, repo, "stash", "push", "-m", "second"); err != nil {
		t.Errorf("background stash push: %v", err)
	}
	if got := gittest.Run(t, repo, "stash", "list"); strings.Count(got, "\n") != 1 {
		t.Errorf("stashes after the background stash push: %q, want two", got)
	}
	if out, err := Command(repo, "commit", "--allow-empty", "-m", "handed off").CombinedOutput(); err != nil {
		t.Errorf("handed-off commit: %s: %v", out, err)
	}
	if got := gittest.Run(t, repo, "log", "-1", "--format=%s"); got != "handed off" {
		t.Errorf("last commit = %q, want the handed-off one", got)
	}
}

func sameFile(t *testing.T, a, b string) bool {
	t.Helper()
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}

func TestInheritedRepositoryIsIgnored(t *testing.T) {
	victim := gittest.NewVictim(t)
	repo := newEnvRepo(t)
	victim.Hijack(t)
	useRepo(t, repo)
	victim.AssertUntouched(t)
}

func TestEachInheritedRepositoryVariableIsIgnored(t *testing.T) {
	for name, value := range map[string]string{
		"GIT_INDEX_FILE":        ".git/index",
		"GIT_COMMON_DIR":        ".git",
		"GIT_OBJECT_DIRECTORY":  ".git/objects",
		"GIT_REFERENCE_BACKEND": ".git",
		"GIT_NAMESPACE":         "",
		"GIT_QUARANTINE_PATH":   ".git/objects",
	} {
		t.Run(name, func(t *testing.T) {
			victim := gittest.NewVictim(t)
			repo := newEnvRepo(t)
			value := filepath.Join(victim.Dir, value)
			switch name {
			case "GIT_REFERENCE_BACKEND":
				value = "files://" + value
			case "GIT_NAMESPACE":
				value = "elsewhere"
			}
			t.Setenv(name, value)
			useRepo(t, repo)

			// A namespace only shows when Git talks to a remote.
			bare := filepath.Join(t.TempDir(), "remote.git")
			gittest.Run(t, repo, "clone", "--bare", repo, bare)
			gittest.Run(t, repo, "remote", "add", "origin", bare)
			if err := NewExecGit().Fetch(context.Background(), repo); err != nil {
				t.Error(err)
			}
			gittest.Run(t, repo, "rev-parse", "--verify", "refs/remotes/origin/own-branch")
			victim.AssertUntouched(t)
		})
	}
}

func TestShellCommandIgnoresInheritedRepository(t *testing.T) {
	victim := gittest.NewVictim(t)
	repo := newEnvRepo(t)
	victim.Hijack(t)
	got, err := NewExecGit().RunShellCommand(context.Background(), repo, "git", "rev-parse", "--absolute-git-dir")
	if err != nil || !sameFile(t, got, filepath.Join(repo, ".git")) {
		t.Errorf("git dir = %q, %v; want the one of %s", got, err, repo)
	}
	victim.AssertUntouched(t)
}

func TestUserConfigurationStillReachesGit(t *testing.T) {
	repo := newEnvRepo(t)
	global := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(global, []byte("[fossor]\n\tglobal = yes\n"), 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "fossor.count")
	t.Setenv("GIT_CONFIG_VALUE_0", "yes")
	t.Setenv("GIT_CONFIG_PARAMETERS", "'fossor.parameters=yes'")
	for _, key := range []string{"fossor.global", "fossor.count", "fossor.parameters"} {
		if got, err := NewExecGit().RunCommand(context.Background(), repo, "config", "--get", key); err != nil || got != "yes" {
			t.Errorf("background %s = %q, %v; want yes", key, got, err)
		}
		if out, err := Command(repo, "config", "--get", key).Output(); err != nil || strings.TrimSpace(string(out)) != "yes" {
			t.Errorf("handed-off %s = %q, %v; want yes", key, out, err)
		}
	}
}

func TestSSHCommandStillReachesGit(t *testing.T) {
	script, marker := markerScript(t)
	repo := newEnvRepo(t)
	gittest.Run(t, repo, "remote", "add", "origin", "ssh://example.invalid/repo.git")
	t.Setenv("GIT_SSH_COMMAND", "'"+script+"'")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := NewExecGit().Fetch(ctx, repo); err == nil {
		t.Error("fetch succeeded through a failing SSH command")
	}
	if !markerExists(t, marker) {
		t.Error("GIT_SSH_COMMAND was not run")
	}
}

func TestReportIgnoredEnv(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("FOSSOR_DEBUG", "1")
	for _, name := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_PREFIX", "GIT_INDEX_FILE"} {
		t.Setenv(name, "") // restores the inherited value afterwards
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	t.Setenv("GIT_SSH_COMMAND", "ssh")
	if ReportIgnoredEnv(&out); out.Len() != 0 {
		t.Errorf("notice = %q without repository variables", out.String())
	}

	t.Setenv("GIT_WORK_TREE", "/secret/tree")
	t.Setenv("GIT_DIR", "/secret/dir")
	ReportIgnoredEnv(&out)
	if want := "fossor: ignoring GIT_DIR, GIT_WORK_TREE from the environment\n"; out.String() != want {
		t.Errorf("notice = %q, want %q", out.String(), want)
	}
	log, err := os.ReadFile(filepath.Join(home, ".cache", "fossor", "debug.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(log), "ignoring GIT_DIR, GIT_WORK_TREE from the environment") || strings.Contains(string(log), "secret") {
		t.Errorf("debug log = %q, want the names without values", log)
	}
}

func TestFixturesIgnoreInheritedRepository(t *testing.T) {
	victim := gittest.NewVictim(t)
	victim.Hijack(t)
	repo := setupTwoRemotes(t, "fork")
	if got := gittest.Run(t, repo, "branch", "--show-current"); got != "topic" {
		t.Errorf("fixture's branch = %q, want topic", got)
	}
	victim.AssertUntouched(t)
}
