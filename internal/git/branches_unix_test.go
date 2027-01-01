//go:build unix

package git

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// wrapGit puts a git in front of the real one that logs its calls and, if old,
// rejects %(ahead-behind) as Git before 2.41 does. calls returns the arguments
// logged since the last time, without "-C <dir>".
func wrapGit(t *testing.T, old bool) (calls func() []string) {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	script := "#!/bin/sh\ndir=$2\nshift 2\nargs=$*\nprintf '%s\\n' \"$args\" >>'" + log + "'\n"
	if old {
		script += `case "$args" in *"%(ahead-behind:"*)
	field=${args#*"%(ahead-behind:"}
	echo "fatal: nom de champ inconnu: ahead-behind:${field%%)*}" >&2
	exit 128;;
esac
`
	}
	script += "exec '" + real + "' -C \"$dir\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return func() []string {
		data, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(log); err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	}
}

// The number of processes does not depend on the number of branches.
func TestBranchListProcesses(t *testing.T) {
	setup := func(t *testing.T, extra int) diffRepo {
		r := branchRepo(t)
		branchShapes(r)
		for i := range extra {
			r.git("branch", fmt.Sprintf("extra-%d", i), "ahead")
		}
		return r
	}
	expect := func(t *testing.T, calls []string, want ...string) {
		t.Helper()
		ok := len(calls) == len(want)
		for i := 0; ok && i < len(want); i++ {
			ok = strings.HasPrefix(calls[i], want[i]+" ")
		}
		if !ok {
			t.Errorf("git was run %d times, want %q:\n%s", len(calls), want, strings.Join(calls, "\n"))
		}
	}

	for _, extra := range []int{0, 40} {
		t.Run(fmt.Sprintf("modern with %d more", extra), func(t *testing.T) {
			r := setup(t, extra)
			calls := wrapGit(t, false)
			branchesByName(t, r.g, r.dir, "main")
			if r.g.noAheadBehind.Load() {
				t.Skip("this git has no %(ahead-behind)")
			}
			expect(t, calls(), "for-each-ref")

			branchesByName(t, r.g, r.dir, "nope")
			expect(t, calls(), "for-each-ref", "for-each-ref", "for-each-ref")
			if r.g.noAheadBehind.Load() {
				t.Error("a missing default branch was taken for an old git")
			}
			r.setRef("refs/remotes/origin/trunk", "ahead")
			calls()
			branchesByName(t, r.g, r.dir, "trunk")
			expect(t, calls(), "for-each-ref", "for-each-ref")
		})
		t.Run(fmt.Sprintf("old with %d more", extra), func(t *testing.T) {
			r := setup(t, extra)
			calls := wrapGit(t, true)
			got := branchesByName(t, r.g, r.dir, "main")
			expect(t, calls(), "for-each-ref", "for-each-ref", "merge-base", "rev-list")
			if got["ahead"].Ahead != 2 || !got["behind"].Merged || !r.g.noAheadBehind.Load() {
				t.Errorf("branches = %+v", got)
			}
			// It is not asked again.
			branchesByName(t, r.g, r.dir, "main")
			expect(t, calls(), "for-each-ref", "merge-base", "rev-list")
		})
	}
}
