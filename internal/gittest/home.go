package gittest

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// Main is the TestMain of packages whose code can reach Fossor's cache directory.
// It gives the tests an empty home and cache directory, so that they never read,
// move or delete the developer's own cache and debug log.
func Main(m *testing.M) {
	os.Exit(runIsolated(m))
}

func runIsolated(m *testing.M) int {
	home, err := os.MkdirTemp("", "fossor-test-home-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer func() { _ = os.RemoveAll(home) }()
	for name, value := range homeVars(home) {
		if err := os.Setenv(name, value); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	return m.Run()
}

// SetHome gives one test an empty home directory of its own. The cache directory
// is the platform default below it.
func SetHome(t testing.TB) (home string) {
	t.Helper()
	home = t.TempDir()
	for name, value := range homeVars(home) {
		t.Setenv(name, value)
	}
	t.Setenv("XDG_CACHE_HOME", "")
	return home
}

// homeVars names every variable from which Go derives the home and cache
// directories on any platform. Setting only some of them would mix the
// developer's real directories with temporary ones.
func homeVars(home string) map[string]string {
	return map[string]string{
		"HOME":           home,
		"USERPROFILE":    home,
		"LocalAppData":   filepath.Join(home, "AppData", "Local"),
		"XDG_CACHE_HOME": filepath.Join(home, ".cache"),
	}
}
