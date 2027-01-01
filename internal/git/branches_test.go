package git

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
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

// setRef also creates branches that `git branch` refuses, such as HEAD.
func (r diffRepo) setRef(ref, target string) {
	r.t.Helper()
	r.git("update-ref", ref, r.git("rev-parse", target))
}

// branchShapes adds a branch for every relation to main.
func branchShapes(r diffRepo) {
	r.git("branch", "same")
	r.git("branch", "behind", "main~1")
	r.git("switch", "-c", "ahead")
	r.commit("ahead 1")
	r.commit("ahead 2")
	r.git("switch", "-c", "diverged", "main~1")
	r.commit("diverged")
	r.git("switch", "-c", "criss-cross", "main~1")
	r.commit("side")
	r.git("merge", "--no-ff", "-m", "merge main", "main")
	r.git("merge", "--no-ff", "-m", "merge diverged", "diverged")
	r.git("switch", "--orphan", "unrelated")
	r.commit("root")
	r.git("switch", "main")
}

// oddNames are legal branch names that a parser or a format could misread.
var oddNames = []string{
	"+plus", "nested/+plus", "-dash", "HEAD", "\u00fcn\u00ef/\u65e5\u672c", "a)b", "a%b", "a%00b", "a%(refname)b", "(paren", "main)", "refs/heads/main",
}

// TestBranchComparison checks both implementations against what
// `git branch --merged` and `git rev-list --count` say about base.
func TestBranchComparison(t *testing.T) {
	type testCase struct {
		name          string
		setup         func(r diffRepo)
		defaultBranch string // "main" if empty
		base          string // refs/heads/<default> if empty, "none" if nothing can be compared
		current       string // "main" if empty, "none" on a detached HEAD
	}
	tests := []testCase{
		{name: "shapes", setup: branchShapes},
		{name: "another branch is current", setup: func(r diffRepo) { branchShapes(r); r.git("switch", "ahead") }, current: "ahead"},
		{name: "other worktrees", setup: func(r diffRepo) {
			branchShapes(r)
			r.addWorktree("behind")
			r.addWorktree("ahead")
			r.addWorktree("--detach")
		}},
		{name: "detached HEAD", setup: func(r diffRepo) { branchShapes(r); r.git("switch", "--detach", "ahead") }, current: "none"},
		{name: "default branch in another worktree", setup: func(r diffRepo) {
			branchShapes(r)
			r.git("switch", "ahead")
			r.addWorktree("main")
		}, current: "ahead"},
		{name: "rebase in progress", setup: func(r diffRepo) {
			r.git("switch", "-c", "topic", "main~1")
			r.write("file", "topic\n")
			r.commitAll()
			r.git("switch", "main")
			r.write("file", "main\n")
			r.commitAll()
			if _, err := r.g.RunCommand(context.Background(), r.dir, "rebase", "main", "topic"); err == nil {
				r.t.Fatal("the rebase did not stop")
			}
		}, current: "none"},
		{name: "tag named like the default branch", setup: func(r diffRepo) { branchShapes(r); r.git("tag", "main", "unrelated") }},
		{name: "default branch only on origin", setup: func(r diffRepo) {
			branchShapes(r)
			r.setRef("refs/remotes/origin/main", "main")
			r.git("switch", "ahead")
			r.git("branch", "-D", "main")
		}, base: "refs/remotes/origin/main", current: "ahead"},
		{name: "local default branch wins over origin", setup: func(r diffRepo) {
			branchShapes(r)
			r.setRef("refs/remotes/origin/main", "ahead")
		}},
		{name: "unknown default branch", setup: branchShapes, defaultBranch: "nope", base: "none"},
		{name: "more than 64 branches", setup: func(r diffRepo) {
			branchShapes(r)
			for i := range 70 {
				r.git("branch", fmt.Sprintf("copy-%d", i), []string{"ahead", "behind", "diverged", "unrelated"}[i%4])
			}
		}},
		{name: "text in subjects", setup: func(r diffRepo) {
			r.git("switch", "-c", "text")
			r.commit("tab\there \x1b[31mred\x01 %00 \u00fc")
			r.git("switch", "main")
		}},
	}
	setupNames := func(r diffRepo) {
		branchShapes(r)
		for i, name := range oddNames {
			r.setRef("refs/heads/"+name, []string{"ahead", "behind", "diverged"}[i%3])
		}
	}
	tests = append(tests, testCase{name: "odd names", setup: setupNames})
	for _, name := range oddNames {
		tests = append(tests, testCase{name: "default branch " + name, setup: setupNames, defaultBranch: name})
	}
	// Not branch names, but origin/HEAD could be tampered with.
	for _, name := range []string{"", "a\x00b", "--exec=x", "main~1", "main^{commit}", "main@{0}", "main)%(refname", "main..ahead"} {
		tests = append(tests, testCase{name: fmt.Sprintf("default branch %q", name), setup: branchShapes, defaultBranch: name, base: "none"})
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := branchRepo(t)
			tc.setup(r)
			defaultBranch := tc.defaultBranch
			if defaultBranch == "" && tc.base == "" || tc.base == "refs/remotes/origin/main" {
				defaultBranch = "main"
			}
			base := tc.base
			if base == "" {
				base = "refs/heads/" + defaultBranch
			}
			current := tc.current
			if current == "" {
				current = "main"
			}

			modern := branchesByName(t, r.g, r.dir, defaultBranch)
			old := NewExecGit()
			old.noAheadBehind.Store(true)
			fallback := branchesByName(t, old, r.dir, defaultBranch)

			want := make(map[string]BranchInfo)
			var merged map[string]bool
			if base != "none" {
				merged = gitSaysMerged(r, base)
			}
			for _, ref := range strings.Split(r.git("for-each-ref", "--format=%(refname)", "refs/heads"), "\n") {
				name := strings.TrimPrefix(ref, "refs/heads/")
				date, subject, _ := strings.Cut(r.git("log", "-1", "--format=%cs %s", ref), " ")
				b := BranchInfo{Name: name, IsCurrent: name == current, Merged: merged[name], LastDate: date, LastMsg: Sanitize(subject)}
				if base != "none" {
					if _, err := fmt.Sscan(r.git("rev-list", "--left-right", "--count", base+"..."+ref), &b.Behind, &b.Ahead); err != nil {
						t.Fatal(err)
					}
				}
				want[name] = b
			}
			for path, got := range map[string]map[string]BranchInfo{"modern": modern, "fallback": fallback} {
				if base == "none" {
					for name, b := range got {
						if b.ComparisonError == nil {
							t.Errorf("%s: %q has no comparison error", path, name)
						}
						b.ComparisonError = nil
						got[name] = b
					}
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("%s: got  %+v\nwant %+v", path, got, want)
				}
			}
		})
	}
}

// gitSaysMerged parses `git branch --merged`: a two-character marker, then a
// name or a description such as "(HEAD detached at 1234567)".
func gitSaysMerged(r diffRepo, base string) map[string]bool {
	r.t.Helper()
	out, err := r.g.runRaw(context.Background(), r.dir, "branch", "--merged="+base)
	if err != nil {
		r.t.Fatal(err)
	}
	merged := make(map[string]bool)
	for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		if len(line) > 2 && !strings.Contains(line[2:], " ") {
			merged[line[2:]] = true
		}
	}
	return merged
}

func TestBranchesKeepTheirOrder(t *testing.T) {
	r := branchRepo(t)
	for i, name := range []string{"oldest", "newest", "middle"} {
		t.Setenv("GIT_COMMITTER_DATE", []string{"2001-01-01T00:00:00Z", "2003-01-01T00:00:00Z", "2002-01-01T00:00:00Z"}[i])
		r.git("switch", "-c", name, "main")
		r.commit(name)
	}
	r.git("branch", "-D", "main")
	for _, old := range []bool{false, true} {
		r.g.noAheadBehind.Store(old)
		branches, err := r.g.GetBranches(context.Background(), r.dir, "middle")
		if err != nil || len(branches) != 3 || branches[0].Name != "newest" || branches[1].Name != "middle" || branches[2].Name != "oldest" {
			t.Errorf("old git %v: %+v, %v", old, branches, err)
		}
	}
}

func TestBranchesOfUnbornRepository(t *testing.T) {
	r := newUnbornRepo(t, "-b", "main")
	for _, old := range []bool{false, true} {
		r.g.noAheadBehind.Store(old)
		if branches, err := r.g.GetBranches(context.Background(), r.dir, "main"); err != nil || len(branches) != 0 {
			t.Errorf("old git %v: %+v, %v", old, branches, err)
		}
	}
}

func TestBranchesFailure(t *testing.T) {
	g := NewExecGit()
	if _, err := g.GetBranches(context.Background(), t.TempDir(), "main"); err == nil {
		t.Error("no error outside a repository")
	}
	if g.noAheadBehind.Load() {
		t.Error("an unrelated failure was taken for an old git")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := g.GetBranches(ctx, branchRepo(t).dir, "main"); err != context.Canceled {
		t.Errorf("cancelled: %v", err)
	}
}

// oneProcessPerBranch is how GetBranches used to compare, for the benchmark.
func oneProcessPerBranch(ctx context.Context, g *ExecGit, path, defaultBranch string) ([]BranchInfo, error) {
	out, err := g.run(ctx, path, "for-each-ref", "--sort=-committerdate", "--format=%(refname:short)\t%(HEAD)\t%(committerdate:short)\t%(subject)", "refs/heads/")
	if err != nil {
		return nil, err
	}
	if _, err := g.run(ctx, path, "branch", "--merged="+defaultBranch); err != nil {
		return nil, err
	}
	var branches []BranchInfo
	for _, line := range strings.Split(out, "\n") {
		b := BranchInfo{Name: strings.SplitN(line, "\t", 2)[0]}
		if b.Name != defaultBranch {
			counts, err := g.run(ctx, path, "rev-list", "--left-right", "--count", "--end-of-options", defaultBranch+"..."+b.Name)
			if err != nil {
				return nil, err
			}
			if _, err := fmt.Sscan(counts, &b.Behind, &b.Ahead); err != nil {
				return nil, err
			}
		}
		branches = append(branches, b)
	}
	return branches, nil
}

// BenchmarkGetBranches lists branches of three commits each that left main at
// different points of its 2000 commits.
func BenchmarkGetBranches(b *testing.B) {
	for _, n := range []int{50, 300} {
		dir := b.TempDir()
		var stream strings.Builder
		commit := func(ref, from string, mark, i int) {
			fmt.Fprintf(&stream, "commit %s\nmark :%d\ncommitter T <t@example.com> %d +0000\ndata 1\nx\n", ref, mark, 1700000000+i)
			if from != "" {
				fmt.Fprintf(&stream, "from %s\n", from)
			}
		}
		for i := range 2000 {
			commit("refs/heads/main", "", i+1, i*60)
		}
		for i := range n {
			ref := fmt.Sprintf("refs/heads/topic-%d", i)
			fork := 1 + i*1999/n
			commit(ref, fmt.Sprintf(":%d", fork), 10000+3*i, fork*60+1)
			commit(ref, "", 10001+3*i, fork*60+2)
			commit(ref, "", 10002+3*i, fork*60+3)
		}
		for _, args := range [][]string{{"init", "-b", "main"}, {"fast-import", "--quiet"}} {
			cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
			cmd.Stdin = strings.NewReader(stream.String())
			if out, err := cmd.CombinedOutput(); err != nil {
				b.Fatalf("git %v: %v: %s", args, err, out)
			}
		}

		ctx := context.Background()
		modern, old := NewExecGit(), NewExecGit()
		old.noAheadBehind.Store(true)
		for _, impl := range []struct {
			name string
			list func() ([]BranchInfo, error)
		}{
			{"per-branch", func() ([]BranchInfo, error) { return oneProcessPerBranch(ctx, modern, dir, "main") }},
			{"modern", func() ([]BranchInfo, error) { return modern.GetBranches(ctx, dir, "main") }},
			{"fallback", func() ([]BranchInfo, error) { return old.GetBranches(ctx, dir, "main") }},
		} {
			b.Run(fmt.Sprintf("%d/%s", n, impl.name), func(b *testing.B) {
				for b.Loop() {
					if branches, err := impl.list(); err != nil || len(branches) != n+1 {
						b.Fatal(len(branches), err)
					}
				}
			})
		}
	}
}
