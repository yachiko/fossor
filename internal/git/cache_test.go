package git

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func useTempCache(t testing.TB) {
	t.Helper()
	old := CacheDir
	CacheDir = t.TempDir()
	t.Cleanup(func() { CacheDir = old })
}

// snapshotPath is the file that holds the non-recursive scan of root.
func snapshotPath(root string) string {
	key, _ := newScanKey(root, false)
	return key.path(CacheDir)
}

func TestDiscoveryCacheReplacesScopeAtomically(t *testing.T) {
	useTempCache(t)

	root := filepath.Join(string(os.PathSeparator), "repos")
	SaveDiscoveryCache(root, false, NextDiscoveryCacheSeq(), []RepoInfo{{Name: "one", Path: "/repos/one"}})
	SaveDiscoveryCache(root, false, NextDiscoveryCacheSeq(), []RepoInfo{{Name: "two", Path: "/repos/two"}})
	got := LoadDiscoveryCache(root, false)
	if len(got) != 1 || got[0].Path != "/repos/two" {
		t.Fatalf("LoadDiscoveryCache() = %#v, want replacement snapshot", got)
	}
	if got := LoadDiscoveryCache(root, true); got != nil {
		t.Fatalf("recursive scope returned %#v, want nil", got)
	}
	path := snapshotPath(root)
	expectMode(t, path, 0600)
	expectMode(t, filepath.Dir(path), 0700)
}

func TestDiscoveryCacheReplacesInvalidData(t *testing.T) {
	useTempCache(t)
	path := snapshotPath("/repos")
	SaveDiscoveryCache("/repos", false, NextDiscoveryCacheSeq(), []RepoInfo{{Path: "/repos/one"}})
	valid, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	otherKey := strings.Replace(string(valid), `"root":`, `"root":"/other","was":`, 1)
	for _, content := range []string{"", "not json", "[]", string(valid[:len(valid)/2]), `{"version":"x"}`, `{"version":2,"repos":[]}`, otherKey} {
		writeTestFile(t, path, content)
		if got := LoadDiscoveryCache("/repos", false); got != nil {
			t.Errorf("rows from %q = %+v, want none", content, got)
		}
		SaveDiscoveryCache("/repos", false, NextDiscoveryCacheSeq(), []RepoInfo{{Path: "/repos/one"}})
		expectFile(t, path, string(valid))
	}
}

func TestDiscoveryCacheKeepsNewerVersions(t *testing.T) {
	useTempCache(t)
	snapshot, single := snapshotPath("/repos"), filepath.Join(CacheDir, singleFileName)
	const newerSnapshot = `{"version":4,"root":"/repos","repos":"unknown"}`
	const newerSingle = `{"version":3,"entries":{}}`
	writeTestFile(t, snapshot, newerSnapshot)
	writeTestFile(t, single, newerSingle)
	if got := LoadDiscoveryCache("/repos", false); got != nil {
		t.Errorf("rows = %+v, want none", got)
	}
	SaveDiscoveryCache("/repos", false, NextDiscoveryCacheSeq(), []RepoInfo{{Path: "/repos/one"}})
	expectFile(t, snapshot, newerSnapshot)
	expectFile(t, single, newerSingle)
}

func TestDiscoveryCacheUnwritableDirectory(t *testing.T) {
	useTempCache(t)
	rows := []RepoInfo{{Path: "/repos/one"}}
	SaveDiscoveryCache("/repos", false, NextDiscoveryCacheSeq(), rows)
	scans := filepath.Join(CacheDir, scansDirName)
	if err := os.Chmod(scans, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(scans, 0700) })
	if os.WriteFile(filepath.Join(scans, "probe"), nil, 0600) == nil {
		t.Skip("permissions are not enforced")
	}
	SaveDiscoveryCache("/other", false, NextDiscoveryCacheSeq(), rows)
	if got := LoadDiscoveryCache("/other", false); got != nil {
		t.Errorf("rows = %+v, want none", got)
	}
	if got := LoadDiscoveryCache("/repos", false); len(got) != 1 {
		t.Errorf("rows = %+v, want the readable snapshot", got)
	}

	// A file where the directory should be: nothing can be created at all.
	CacheDir = filepath.Join(t.TempDir(), "file")
	writeTestFile(t, CacheDir, "data")
	SaveDiscoveryCache("/repos", false, NextDiscoveryCacheSeq(), rows)
	if got := LoadDiscoveryCache("/repos", false); got != nil {
		t.Errorf("rows = %+v, want none", got)
	}
	expectFile(t, CacheDir, "data")
}

func TestFailedWriteLeavesNoTemporaryFile(t *testing.T) {
	dir := t.TempDir()
	failure := errors.New("disk full")
	path := filepath.Join(dir, "file")
	if err := writeFileAtomically(path, time.Time{}, os.Rename, func(io.Writer) error { return failure }); !errors.Is(err, failure) {
		t.Errorf("error = %v, want %v", err, failure)
	}
	if err := writeFileAtomically(path, time.Time{}, func(string, string) error { return failure }, func(io.Writer) error { return nil }); !errors.Is(err, failure) {
		t.Errorf("error = %v, want %v", err, failure)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Errorf("directory = %v, %v; want it empty", entries, err)
	}
}

func TestDiscoveryCachePersistsDefaultBranchCheckTime(t *testing.T) {
	useTempCache(t)

	checkedAt := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	SaveDiscoveryCache("/repos", false, NextDiscoveryCacheSeq(), []RepoInfo{{Path: "/repos/one", DefaultBranch: "develop", DefaultBranchCheckedAt: checkedAt}})
	got := LoadDiscoveryCache("/repos", false)
	if len(got) != 1 || !got[0].DefaultBranchCheckedAt.Equal(checkedAt) {
		t.Fatalf("LoadDiscoveryCache() = %#v, want check time %v", got, checkedAt)
	}
}

func TestDiscoveryCacheDropsStaleSnapshot(t *testing.T) {
	useTempCache(t)

	root := filepath.Join(string(os.PathSeparator), "repos")
	older, newer := NextDiscoveryCacheSeq(), NextDiscoveryCacheSeq()
	SaveDiscoveryCache(root, false, newer, []RepoInfo{{Name: "new", Path: "/repos/new"}})
	SaveDiscoveryCache(root, false, older, []RepoInfo{{Name: "old", Path: "/repos/old"}})
	got := LoadDiscoveryCache(root, false)
	if len(got) != 1 || got[0].Path != "/repos/new" {
		t.Fatalf("LoadDiscoveryCache() = %#v, want newer snapshot", got)
	}

	// Sequences are tracked per scope.
	SaveDiscoveryCache(root, true, older, []RepoInfo{{Name: "old", Path: "/repos/old"}})
	if got := LoadDiscoveryCache(root, true); len(got) != 1 {
		t.Fatalf("recursive scope = %#v, want its own snapshot", got)
	}
}

func TestSpellingsOfOneRootShareSnapshot(t *testing.T) {
	useTempCache(t)
	parent := t.TempDir()
	real, link := filepath.Join(parent, "real"), filepath.Join(parent, "link")
	makeDirs(t, real, "sub/.git")
	if err := os.Symlink(real, link); err != nil {
		t.Skip(err)
	}
	outside := filepath.Join(parent, "really", "other")
	SaveDiscoveryCache(link, false, NextDiscoveryCacheSeq(), []RepoInfo{
		{Path: link, Name: "link"}, {Path: filepath.Join(link, "sub"), Name: "sub"}, {Path: outside, Name: "other"},
	})

	t.Chdir(real)
	for given, want := range map[string]string{
		link: link, real: real, ".": real, "sub/..": real,
		real + string(filepath.Separator): real, link + string(filepath.Separator): link,
	} {
		got := LoadDiscoveryCache(given, false)
		if len(got) != 3 || got[0].Path != want || got[0].Name != filepath.Base(want) ||
			got[1].Path != filepath.Join(want, "sub") || got[1].Name != "sub" || got[2].Path != outside {
			t.Errorf("rows for %q = %+v, want them below %s", given, got, want)
		}
	}
	if entries, err := os.ReadDir(filepath.Join(CacheDir, scansDirName)); err != nil || len(entries) != 1 {
		t.Errorf("snapshots = %v, %v; want one", entries, err)
	}

	// The link's new target is another directory with rows of its own.
	if err := errors.Join(os.Remove(link), os.Mkdir(filepath.Join(parent, "new"), 0755), os.Symlink(filepath.Join(parent, "new"), link)); err != nil {
		t.Fatal(err)
	}
	if got := LoadDiscoveryCache(link, false); got != nil {
		t.Errorf("rows after retargeting the link = %+v, want none", got)
	}
}
