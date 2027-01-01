package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// newStashRepo returns a repository with the stashes "first" (on top) and
// "second", each holding its name in file.txt, and their commits by name.
func newStashRepo(t *testing.T) (r diffRepo, commits map[string]string) {
	t.Helper()
	r = newDiffRepo(t)
	r.git("config", "core.autocrlf", "false")
	r.write("file.txt", "base\n")
	r.commitAll()
	commits = make(map[string]string)
	for _, name := range []string{"second", "first"} {
		commits[name] = r.stash(name)
	}
	return r, commits
}

func (r diffRepo) stash(name string) (commit string) {
	r.t.Helper()
	r.write("file.txt", name+"\n")
	r.git("stash", "push", "-m", name)
	return r.git("rev-parse", "stash@{0}")
}

func (r diffRepo) assertStashes(want ...string) {
	r.t.Helper()
	stashes, err := r.g.GetStashes(context.Background(), r.dir)
	if err != nil {
		r.t.Fatal(err)
	}
	var got []string
	for _, s := range stashes {
		got = append(got, s.Message[strings.LastIndex(s.Message, " ")+1:])
	}
	if !slices.Equal(got, want) {
		r.t.Errorf("stashes = %q, want %q", got, want)
	}
}

func (r diffRepo) assertFile(want string) {
	r.t.Helper()
	got, err := os.ReadFile(filepath.Join(r.dir, "file.txt"))
	if err != nil || string(got) != want {
		r.t.Errorf("file.txt = %q, %v; want %q", got, err, want)
	}
}

func TestGetStashesReturnsCommits(t *testing.T) {
	r, commits := newStashRepo(t)
	got, err := r.g.GetStashes(context.Background(), r.dir)
	if err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"first", "second"} {
		ref := "stash@{" + string(rune('0'+i)) + "}"
		if i >= len(got) || got[i].Commit != commits[name] || got[i].Ref != ref || !strings.HasSuffix(got[i].Message, name) {
			t.Fatalf("stashes = %+v, want %s at %s with commit %s", got, name, ref, commits[name])
		}
	}
}

func TestStashIsFoundAfterTheListShifted(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		run  func(r diffRepo, commit string) error
		left []string
		file string
	}{
		{"drop", func(r diffRepo, c string) error { return r.g.DropStash(ctx, r.dir, c) }, []string{"third", "first"}, "base\n"},
		{"pop", func(r diffRepo, c string) error { return r.g.PopStash(ctx, r.dir, c) }, []string{"third", "first"}, "second\n"},
		{"apply", func(r diffRepo, c string) error { return r.g.ApplyStash(ctx, r.dir, c) }, []string{"third", "first", "second"}, "second\n"},
		{"show", func(r diffRepo, c string) error {
			diff, err := r.g.GetStashDiff(ctx, r.dir, c)
			if err == nil && !strings.Contains(diff.Text, "+second") {
				err = errors.New("wrong diff: " + diff.Text)
			}
			return err
		}, []string{"third", "first", "second"}, "base\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, commits := newStashRepo(t)
			r.stash("third") // stash@{1}, where "second" was, is now "first"
			if err := tc.run(r, commits["second"]); err != nil {
				t.Fatal(err)
			}
			r.assertStashes(tc.left...)
			r.assertFile(tc.file)
		})
	}
}

func TestStashDroppedElsewhereIsRefused(t *testing.T) {
	g := NewExecGit()
	for name, run := range map[string]func(context.Context, string, string) error{
		"drop": g.DropStash, "pop": g.PopStash, "apply": g.ApplyStash,
	} {
		t.Run(name, func(t *testing.T) {
			r, commits := newStashRepo(t)
			r.stash("third")
			r.git("stash", "drop", "stash@{1}")
			if err := run(context.Background(), r.dir, commits["first"]); !errors.Is(err, ErrStashChanged) {
				t.Errorf("err = %v, want ErrStashChanged", err)
			}
			r.assertStashes("third", "second")
			r.assertFile("base\n")
		})
	}
}

// The list changes after the position was looked up: the worst moment.
func TestDropPutsBackAStashItDidNotMean(t *testing.T) {
	r, commits := newStashRepo(t)
	r.stash("third")
	if err := dropStashAt(r.dir, "stash@{1}", commits["second"]); !errors.Is(err, ErrStashChanged) {
		t.Errorf("err = %v, want ErrStashChanged", err)
	}
	r.assertStashes("first", "third", "second")
	if got := r.git("rev-parse", "stash@{0}"); got != commits["first"] {
		t.Errorf("restored commit = %s, want %s", got, commits["first"])
	}
}

func TestPopKeepsAStashThatDoesNotApply(t *testing.T) {
	t.Run("dirty file", func(t *testing.T) {
		r, commits := newStashRepo(t)
		r.write("file.txt", "local\n")
		err := r.g.PopStash(context.Background(), r.dir, commits["second"])
		if err == nil || strings.Contains(err.Error(), "\n") || !strings.Contains(err.Error(), "stash kept") {
			t.Errorf("err = %v, want one line saying the stash was kept", err)
		}
		r.assertStashes("first", "second")
		r.assertFile("local\n")
	})
	t.Run("conflict", func(t *testing.T) {
		r, commits := newStashRepo(t)
		r.write("file.txt", "committed\n")
		r.commitAll()
		if err := r.g.PopStash(context.Background(), r.dir, commits["second"]); err == nil {
			t.Error("conflict was not reported")
		}
		r.assertStashes("first", "second")
	})
}
