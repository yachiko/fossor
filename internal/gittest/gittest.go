// Package gittest runs Git for test fixtures and keeps tests out of the
// developer's home directory. Fixtures must work from anywhere, including a Git
// hook, whose environment names the developer's repository.
package gittest

import (
	"context"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yachiko/fossor/internal/gitexec"
)

// Command returns a Git process for a fixture in dir. Besides the repository
// variables, it drops inherited -c options and commit identities, and ignores
// user and system configuration. Append to its Env to add variables.
func Command(dir string, args ...string) *exec.Cmd {
	cmd := gitexec.Command(context.Background(), append([]string{"-C", dir}, args...)...)
	cmd.Env = slices.DeleteFunc(cmd.Env, func(entry string) bool {
		for _, prefix := range []string{"GIT_CONFIG_", "GIT_AUTHOR_", "GIT_COMMITTER_"} {
			if strings.HasPrefix(entry, prefix) {
				return true
			}
		}
		return false
	})
	cmd.Env = append(cmd.Env, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	return cmd
}

// Run runs Git in dir and returns its trimmed output.
func Run(t testing.TB, dir string, args ...string) string {
	t.Helper()
	out, err := Command(dir, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %q in %s: %s: %v", args, dir, out, err)
	}
	return strings.TrimSpace(string(out))
}

// Init creates a repository in dir with an identity and an initial commit.
func Init(t testing.TB, dir string) {
	t.Helper()
	Run(t, dir, "init")
	Run(t, dir, "config", "user.email", "test@test.com")
	Run(t, dir, "config", "user.name", "Test")
	Run(t, dir, "commit", "--allow-empty", "-m", "initial commit")
}

// Victim is a temporary repository that inherited variables point at. It stands
// for the developer's own repository, which nothing may touch.
type Victim struct {
	Dir   string
	files map[string]string
	state map[string]string
}

// NewVictim creates a victim with a branch, a stash and an uncommitted file.
func NewVictim(t testing.TB) *Victim {
	t.Helper()
	v := &Victim{Dir: t.TempDir()}
	Init(t, v.Dir)
	Run(t, v.Dir, "branch", "victim-branch")
	v.write(t, "stashed.txt")
	Run(t, v.Dir, "stash", "push", "--include-untracked", "-m", "victim stash")
	v.write(t, "victim.txt")
	v.files, v.state = v.snapshot(t)
	return v
}

func (v *Victim) write(t testing.TB, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(v.Dir, name), []byte("victim\n"), 0644); err != nil {
		t.Fatal(err)
	}
}

// Hijack points GIT_DIR and GIT_WORK_TREE at the victim for the rest of the test.
func (v *Victim) Hijack(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_DIR", filepath.Join(v.Dir, ".git"))
	t.Setenv("GIT_WORK_TREE", v.Dir)
}

// AssertUntouched fails the test if any file of the victim has changed.
func (v *Victim) AssertUntouched(t testing.TB) {
	t.Helper()
	files, state := v.snapshot(t)
	for command, before := range v.state {
		if state[command] != before {
			t.Errorf("victim's git %s = %q, was %q", command, state[command], before)
		}
	}
	if !maps.Equal(files, v.files) {
		var changed []string
		for name, content := range files {
			if before, ok := v.files[name]; !ok || before != content {
				changed = append(changed, name)
			}
		}
		for name := range v.files {
			if _, ok := files[name]; !ok {
				changed = append(changed, name)
			}
		}
		slices.Sort(changed)
		t.Errorf("victim repository was modified: %v", changed)
	}
}

// snapshot reads every file below the victim, and what Git reports about it.
func (v *Victim) snapshot(t testing.TB) (files, state map[string]string) {
	t.Helper()
	files, state = make(map[string]string), make(map[string]string)
	for _, args := range [][]string{
		{"--no-optional-locks", "status", "--porcelain"},
		{"stash", "list"},
		{"rev-parse", "HEAD"},
		{"config", "--local", "--list"},
	} {
		state[strings.Join(args, " ")] = Run(t, v.Dir, args...)
	}
	err := filepath.WalkDir(v.Dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		content := ""
		if entry.Type().IsRegular() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			content = string(data)
		}
		files[strings.TrimPrefix(path, v.Dir)] = content
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files, state
}
