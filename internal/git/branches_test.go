package git

import (
	"context"
	"path/filepath"
	"testing"
)

// branchRepo is a repository on branch main with two commits, "one" and "two".
func branchRepo(t *testing.T) diffRepo {
	t.Helper()
	r := newUnbornRepo(t, "-b", "main")
	r.git("config", "user.email", "test@test.com")
	r.git("config", "user.name", "Test")
	r.commit("one")
	r.commit("two")
	return r
}

func (r diffRepo) commit(subject string) {
	r.t.Helper()
	r.git("commit", "--allow-empty", "-m", subject)
}

func (r diffRepo) addWorktree(args ...string) {
	r.t.Helper()
	r.git(append([]string{"worktree", "add", filepath.Join(r.t.TempDir(), "wt")}, args...)...)
}

func branchesByName(t *testing.T, g *ExecGit, dir, defaultBranch string) map[string]BranchInfo {
	t.Helper()
	list, err := g.GetBranches(context.Background(), dir, defaultBranch)
	if err != nil {
		t.Fatal(err)
	}
	byName := make(map[string]BranchInfo, len(list))
	for _, b := range list {
		byName[b.Name] = b
	}
	if len(byName) != len(list) {
		t.Fatalf("duplicate names in %+v", list)
	}
	return byName
}

// `git branch` marks a branch of another worktree with "+", which once made it
// look unmerged.
func TestMergedBranchInAnotherWorktree(t *testing.T) {
	r := branchRepo(t)
	r.addWorktree("-b", "merged", "main~1")
	r.git("switch", "-c", "unmerged")
	r.commit("three")
	r.git("switch", "main")
	r.addWorktree("unmerged")

	got := branchesByName(t, r.g, r.dir, "main")
	if !got["merged"].Merged {
		t.Errorf("merged branch in another worktree = %+v", got["merged"])
	}
	if got["unmerged"].Merged {
		t.Errorf("unmerged branch in another worktree = %+v", got["unmerged"])
	}
	if !got["main"].Merged || !got["main"].IsCurrent || len(got) != 3 {
		t.Errorf("branches = %+v", got)
	}
}
