package git

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/yachiko/fossor/internal/gittest"
)

func writeTestFile(t testing.TB, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func expectFile(t testing.TB, path, want string) {
	t.Helper()
	if got, err := os.ReadFile(path); err != nil || string(got) != want {
		t.Errorf("%s = %q, %v; want %q", path, got, err, want)
	}
}

func expectMissing(t testing.TB, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("%s: %v, want it missing", path, err)
		}
	}
}

func TestCacheDirFollowsPlatform(t *testing.T) {
	home := gittest.SetHome(t)
	expect := func(want string) {
		t.Helper()
		if got, err := cacheDir(); err != nil || got != want {
			t.Errorf("cacheDir() = %q, %v; want %q", got, err, want)
		}
	}
	switch runtime.GOOS {
	case "darwin":
		expect(filepath.Join(home, "Library", "Caches", "fossor"))
	case "windows":
		expect(filepath.Join(home, "AppData", "Local", "fossor"))
	default:
		expect(filepath.Join(home, ".cache", "fossor"))
		t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "xdg"))
		expect(filepath.Join(home, "xdg", "fossor"))
		t.Setenv("XDG_CACHE_HOME", "relative")
		expect(filepath.Join(home, ".cache", "fossor"))
	}
}

// setMovedHome returns the legacy directory and a current one that differs from it.
func setMovedHome(t *testing.T) (legacy, dir string) {
	t.Helper()
	home := gittest.SetHome(t)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "xdg"))
	dir, err := cacheDir()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(home, ".cache", "fossor"), dir
}

func TestLegacyFilesMoveOnce(t *testing.T) {
	legacy, dir := setMovedHome(t)
	t.Setenv("FOSSOR_DEBUG", "1")
	writeTestFile(t, filepath.Join(legacy, debugLogName), "old line\n")
	writeTestFile(t, filepath.Join(legacy, debugLogName+".1"), "older line\n")
	writeTestFile(t, filepath.Join(legacy, singleFileName), `{"version":2,"entries":[{"root_dir":"/repos","recursive":false,"repos":[{"Path":"/repos/one"}]}]}`)

	StartDebugLog()()
	expectMissing(t, legacy)
	expectFile(t, filepath.Join(dir, debugLogName), "old line\n")
	expectFile(t, filepath.Join(dir, debugLogName+".1"), "older line\n")
	expectMode(t, dir, 0700)
	if got := LoadDiscoveryCache("/repos", false); len(got) != 1 || got[0].Path != "/repos/one" {
		t.Errorf("rows after the move = %+v, want the legacy ones", got)
	}
}

func TestLegacyMoveKeepsWhatIsNotItsOwn(t *testing.T) {
	legacy, dir := setMovedHome(t)
	writeTestFile(t, filepath.Join(legacy, debugLogName), "legacy\n")
	writeTestFile(t, filepath.Join(dir, debugLogName), "current\n")
	writeTestFile(t, filepath.Join(legacy, "notes.txt"), "user's\n")
	newer := `{"version":3,"entries":[]}`
	writeTestFile(t, filepath.Join(legacy, singleFileName), newer)

	if got := LoadDiscoveryCache("/repos", false); got != nil {
		t.Errorf("rows = %+v, want none", got)
	}
	expectFile(t, filepath.Join(legacy, debugLogName), "legacy\n")
	expectFile(t, filepath.Join(dir, debugLogName), "current\n")
	expectFile(t, filepath.Join(legacy, "notes.txt"), "user's\n")
	expectFile(t, filepath.Join(legacy, singleFileName), newer)
}

func TestLegacyDirectoryInUseIsLeftAlone(t *testing.T) {
	legacy, dir := setMovedHome(t)
	writeTestFile(t, filepath.Join(legacy, debugLogName), "log\n")
	writeTestFile(t, filepath.Join(legacy, scansDirName, "a.json"), "{}")
	LoadDiscoveryCache("/repos", false)
	expectFile(t, filepath.Join(legacy, debugLogName), "log\n")
	expectMissing(t, dir)
}

func TestLegacyMoveWithLinkedDirectories(t *testing.T) {
	legacy, dir := setMovedHome(t)
	writeTestFile(t, filepath.Join(dir, debugLogName), "log\n")
	if err := os.MkdirAll(filepath.Dir(legacy), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, legacy); err != nil {
		t.Skip(err)
	}
	LoadDiscoveryCache("/repos", false)
	expectFile(t, filepath.Join(legacy, debugLogName), "log\n") // through the link
}

// Moving to another file system copies, which the tests cannot provoke portably.
func TestCopyFileKeepsTime(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "from"), filepath.Join(dir, "to")
	writeTestFile(t, from, "data")
	modified := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(from, modified, modified); err != nil {
		t.Fatal(err)
	}
	if err := copyFile(from, to); err != nil {
		t.Fatal(err)
	}
	expectFile(t, to, "data")
	expectMode(t, to, 0600)
	if info, err := os.Stat(to); err != nil || !info.ModTime().Equal(modified) {
		t.Errorf("copy = %v, %v; want modification time %v", info, err, modified)
	}
	moveFile(from, filepath.Join(dir, "missing", "to"))
	expectFile(t, from, "data") // a failed move keeps the file
}

func TestStaleTempsAreRemoved(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	for name, age := range map[string]time.Duration{tempPrefix + "old": 2 * time.Hour, tempPrefix + "new": time.Minute, "other": 2 * time.Hour} {
		path := filepath.Join(dir, name)
		writeTestFile(t, path, "")
		if err := os.Chtimes(path, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	removeStaleTemps(dir, now)
	expectMissing(t, filepath.Join(dir, tempPrefix+"old"))
	expectFile(t, filepath.Join(dir, tempPrefix+"new"), "")
	expectFile(t, filepath.Join(dir, "other"), "")
}
