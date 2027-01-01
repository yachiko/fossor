package gitexec

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestRepositoryVarsAreRemovedAndOthersKept(t *testing.T) {
	removed := []string{
		"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_COMMON_DIR", "GIT_CONFIG", "GIT_DIR",
		"GIT_GRAFT_FILE", "GIT_IMPLICIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_INTERNAL_SUPER_PREFIX",
		"GIT_NAMESPACE", "GIT_NO_REPLACE_OBJECTS", "GIT_OBJECT_DIRECTORY", "GIT_PREFIX",
		"GIT_QUARANTINE_PATH", "GIT_REFERENCE_BACKEND", "GIT_REPLACE_REF_BASE", "GIT_SHALLOW_FILE",
		"GIT_WORK_TREE",
	}
	kept := []string{
		"GIT_ALLOW_PROTOCOL", "GIT_ASKPASS", "GIT_AUTHOR_DATE", "GIT_AUTHOR_EMAIL", "GIT_AUTHOR_NAME",
		"GIT_CEILING_DIRECTORIES", "GIT_COMMITTER_DATE", "GIT_COMMITTER_EMAIL", "GIT_COMMITTER_NAME",
		"GIT_CONFIG_COUNT", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_KEY_0", "GIT_CONFIG_NOSYSTEM",
		"GIT_CONFIG_PARAMETERS", "GIT_CONFIG_SYSTEM", "GIT_CONFIG_VALUE_0", "GIT_EDITOR", "GIT_EXEC_PATH",
		"GIT_HTTP_LOW_SPEED_LIMIT", "GIT_HTTP_USER_AGENT", "GIT_SEQUENCE_EDITOR", "GIT_SSH",
		"GIT_SSH_COMMAND", "GIT_TERMINAL_PROMPT", "GIT_TRACE", "GIT_TRACE2_EVENT",
		"HOME", "HTTPS_PROXY", "LC_ALL", "XDG_CONFIG_HOME",
	}
	for _, name := range slices.Concat(removed, kept) {
		t.Setenv(name, "value")
	}

	env := Command(context.Background(), "version").Env
	for _, name := range removed {
		if slices.Contains(env, name+"=value") {
			t.Errorf("%s reaches git", name)
		}
	}
	for _, name := range kept {
		if !slices.Contains(env, name+"=value") {
			t.Errorf("%s does not reach git", name)
		}
	}
	if got := IgnoredVars(); !slices.Equal(got, removed) {
		t.Errorf("IgnoredVars() = %v, want %v", got, removed)
	}
}

// A newer Git may add variables to its list; each needs a deliberate decision.
func TestInstalledGitListsNoUnknownVariables(t *testing.T) {
	out, err := Command(context.Background(), "rev-parse", "--local-env-vars").Output()
	if err != nil {
		t.Fatal(err)
	}
	decided := append(slices.Clone(repositoryVars), "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT")
	for _, name := range strings.Fields(string(out)) {
		if !slices.Contains(decided, name) {
			t.Errorf("git lists %s as repository-local; decide whether to remove it", name)
		}
	}
}

func TestEmptyRepositoryVarIsRemoved(t *testing.T) {
	for _, name := range IgnoredVars() {
		t.Setenv(name, "") // restores it afterwards
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	if got := IgnoredVars(); got != nil {
		t.Errorf("IgnoredVars() = %v in a clean environment", got)
	}
	t.Setenv("GIT_DIR", "") // Git treats an empty value as set
	if got := IgnoredVars(); !slices.Equal(got, []string{"GIT_DIR"}) {
		t.Errorf("IgnoredVars() = %v, want GIT_DIR", got)
	}
	if slices.Contains(Environ(), "GIT_DIR=") {
		t.Error("an empty GIT_DIR reaches git")
	}
}
