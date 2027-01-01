// Package gitexec is the only place that starts Git, or a program that may run
// Git, for production code and tests alike; TestOnlyThisPackageStartsGit enforces
// that. It is separate from
// package git so that package's own tests can share it without an import cycle.
package gitexec

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
)

// repositoryVars are the environment variables that tie Git to one repository.
// They take precedence over -C and the working directory, and Git exports them
// to hooks, `rebase --exec`, `bisect run` and aliases. Inherited by Fossor, they
// would make every command read and write that one repository.
//
// The first group is the output of `git rev-parse --local-env-vars` in Git
// 2.98.0, without GIT_CONFIG_PARAMETERS and GIT_CONFIG_COUNT. Those two (and the
// GIT_CONFIG_KEY_<n> / GIT_CONFIG_VALUE_<n> pairs) are kept: they carry `-c`
// options, which a user may set on purpose for every Git they run, and cannot
// select a repository, because Git reads core.worktree and core.bare only from
// the repository's own config file. Git keeps the same two when it enters a
// submodule. Options that Fossor passes with -c still win: Git applies inherited
// ones first and the last value counts.
var repositoryVars = []string{
	"GIT_ALTERNATE_OBJECT_DIRECTORIES",
	"GIT_CONFIG", // the file `git config` reads instead of the repository's
	"GIT_OBJECT_DIRECTORY",
	"GIT_DIR",
	"GIT_WORK_TREE",
	"GIT_IMPLICIT_WORK_TREE",
	"GIT_GRAFT_FILE",
	"GIT_INDEX_FILE",
	"GIT_NO_REPLACE_OBJECTS",
	"GIT_REPLACE_REF_BASE",
	"GIT_PREFIX",
	"GIT_SHALLOW_FILE",
	"GIT_COMMON_DIR",

	// Not in that list, but equally bound to one repository.
	"GIT_INTERNAL_SUPER_PREFIX", // listed by older Git versions
	"GIT_NAMESPACE",             // hides the refs of a local remote
	"GIT_QUARANTINE_PATH",       // set with GIT_OBJECT_DIRECTORY in pre-receive; forbids ref updates
	"GIT_REFERENCE_BACKEND",     // can name another repository's refs by URI
}

// Command returns a Git process that ignores inherited repository variables, so
// -C or the working directory alone decides which repository it uses. Callers
// may append to its Env, but must not replace it.
func Command(ctx context.Context, args ...string) *exec.Cmd {
	return Program(ctx, "git", args...)
}

// Program is Command for another program that works on a repository, such as the
// user's editor. Any Git it runs must find that repository too.
func Program(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = Environ()
	return cmd
}

// Environ returns the environment without repository variables.
func Environ() []string {
	return slices.DeleteFunc(os.Environ(), func(entry string) bool {
		_, found := repositoryVar(entry)
		return found
	})
}

// IgnoredVars names the repository variables present in the environment.
func IgnoredVars() []string {
	var names []string
	for _, entry := range os.Environ() {
		if name, found := repositoryVar(entry); found {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// repositoryVar returns the repository variable that a NAME=value entry sets.
func repositoryVar(entry string) (string, bool) {
	name, _, _ := strings.Cut(entry, "=")
	if runtime.GOOS == "windows" {
		name = strings.ToUpper(name) // names are case-insensitive there
	}
	return name, slices.Contains(repositoryVars, name)
}
