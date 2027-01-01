package git

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yachiko/fossor/internal/gitexec"
)

// singleFileWith returns a repositories.json with one row per root.
func singleFileWith(t testing.TB, roots ...string) string {
	t.Helper()
	type entry struct {
		RootDir   string     `json:"root_dir"`
		Recursive bool       `json:"recursive"`
		Repos     []RepoInfo `json:"repos"`
	}
	entries := []entry{}
	for _, root := range roots {
		entries = append(entries, entry{RootDir: root, Repos: []RepoInfo{{Path: filepath.Join(root, "one"), Branch: "imported"}}})
	}
	b, err := json.Marshal(map[string]any{"version": singleFileVersion, "entries": entries})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func snapshotBranch(root string) string {
	if rows := LoadDiscoveryCache(root, false); len(rows) == 1 {
		return rows[0].Branch
	}
	return ""
}

func TestSingleFileIsImportedOnce(t *testing.T) {
	useTempCache(t)
	path := filepath.Join(CacheDir, singleFileName)
	writeTestFile(t, path, singleFileWith(t, "/a", "/b", "/c"))
	used := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, used, used); err != nil {
		t.Fatal(err)
	}

	if got := snapshotBranch("/a"); got != "imported" {
		t.Errorf("first load after the upgrade = %q, want the old rows", got)
	}
	SaveDiscoveryCache("/a", false, NextDiscoveryCacheSeq(), []RepoInfo{{Path: "/a/one", Branch: "new"}})
	expectMissing(t, path)
	if info, err := os.Stat(snapshotPath("/b")); err != nil || !info.ModTime().Equal(used) {
		t.Errorf("imported snapshot = %v, %v; want the single file's time %v", info, err, used)
	}
	for root, want := range map[string]string{"/a": "new", "/b": "imported", "/c": "imported"} {
		if got := snapshotBranch(root); got != want {
			t.Errorf("%s = %q, want %q", root, got, want)
		}
	}

	// A removed snapshot stays removed.
	if err := os.Remove(snapshotPath("/b")); err != nil {
		t.Fatal(err)
	}
	importSingleFile(CacheDir)
	if got := snapshotBranch("/b"); got != "" {
		t.Errorf("removed snapshot came back as %q", got)
	}
}

func TestDamagedSingleFileIsRemoved(t *testing.T) {
	for _, content := range []string{"", "not json", `{"version":1,"entries":[]}`, singleFileWith(t, "/a")[:30]} {
		useTempCache(t)
		path := filepath.Join(CacheDir, singleFileName)
		writeTestFile(t, path, content)
		if got := LoadDiscoveryCache("/a", false); got != nil {
			t.Errorf("rows from %q = %+v, want none", content, got)
		}
		SaveDiscoveryCache("/a", false, NextDiscoveryCacheSeq(), nil)
		expectMissing(t, path)
	}
}

func TestSingleFileStaysIfImportFails(t *testing.T) {
	useTempCache(t)
	path := filepath.Join(CacheDir, singleFileName)
	content := singleFileWith(t, "/a")
	writeTestFile(t, path, content)
	writeTestFile(t, filepath.Join(CacheDir, scansDirName), "in the way")
	importSingleFile(CacheDir)
	expectFile(t, path, content)
}

func TestImportIsBounded(t *testing.T) {
	useTempCache(t)
	existing := t.TempDir()
	roots := []string{existing}
	for i := range maxSnapshots + 10 {
		roots = append(roots, filepath.Join(existing, "gone", strconv.Itoa(i)))
	}
	writeTestFile(t, filepath.Join(CacheDir, singleFileName), singleFileWith(t, roots...))
	importSingleFile(CacheDir)
	if entries, err := os.ReadDir(filepath.Join(CacheDir, scansDirName)); err != nil || len(entries) != maxSnapshots {
		t.Errorf("imported %d snapshots, %v; want %d", len(entries), err, maxSnapshots)
	}
	for root, want := range map[string]string{existing: "imported", roots[len(roots)-1]: "imported", roots[1]: ""} {
		if got := snapshotBranch(root); got != want {
			t.Errorf("%s = %q, want %q", root, got, want)
		}
	}
}

// evictAt saves a snapshot per root, last used that long before now, and evicts.
func evictAt(t *testing.T, now time.Time, current string, unused map[string]time.Duration) {
	t.Helper()
	for root, age := range unused {
		key, spelled := newScanKey(root, false)
		if err := writeSnapshot(key.path(CacheDir), key, spelled, nil, now.Add(-age), os.Rename); err != nil {
			t.Fatal(err)
		}
	}
	key, _ := newScanKey(current, false)
	evictSnapshots(CacheDir, key, now)
}

func snapshotExists(root string) bool {
	_, err := os.Lstat(snapshotPath(root))
	return err == nil
}

func TestEvictionByAge(t *testing.T) {
	useTempCache(t)
	const day = 24 * time.Hour
	existing := t.TempDir()
	root := func(name string) string {
		path := filepath.Join(existing, name)
		if strings.HasPrefix(name, "existing") {
			makeDirs(t, path, ".")
		}
		return path
	}
	unused := map[string]time.Duration{
		root("missing-recent"):  missingRootGrace - day,
		root("missing-old"):     missingRootGrace + day,
		root("existing-old"):    maxUnused - day,
		root("existing-unused"): maxUnused + day,
		root("current-missing"): 10 * maxUnused,
		root("future"):          -day,
	}
	damaged, newer := filepath.Join(CacheDir, scansDirName, "damaged.json"), filepath.Join(CacheDir, scansDirName, "newer.json")
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	for path, content := range map[string]string{damaged: "{", newer: `{"version":4,"repos":[]}`} {
		writeTestFile(t, path, content)
		if err := os.Chtimes(path, now.Add(-2*maxUnused), now.Add(-2*maxUnused)); err != nil {
			t.Fatal(err)
		}
	}
	evictAt(t, now, root("current-missing"), unused)
	for name, want := range map[string]bool{
		"missing-recent": true, "missing-old": false, "existing-old": true, "existing-unused": false,
		"current-missing": true, "future": true,
	} {
		if got := snapshotExists(root(name)); got != want {
			t.Errorf("%s: kept = %v, want %v", name, got, want)
		}
	}
	expectMissing(t, damaged)
	expectFile(t, newer, `{"version":4,"repos":[]}`)
}

func TestEvictionByNumber(t *testing.T) {
	useTempCache(t)
	existing := t.TempDir()
	unused := make(map[string]time.Duration)
	root := func(i int) string { return filepath.Join(existing, strconv.Itoa(i)) }
	for i := range maxSnapshots + 5 {
		unused[root(i)] = time.Duration(i) * time.Minute
	}
	current := root(maxSnapshots + 4) // the least recently used
	evictAt(t, time.Now(), current, unused)
	for i := range maxSnapshots + 5 {
		if got, want := snapshotExists(root(i)), i < maxSnapshots-1 || root(i) == current; got != want {
			t.Errorf("snapshot %d: kept = %v, want %v", i, got, want)
		}
	}
}

func TestLoadingCountsAsUse(t *testing.T) {
	useTempCache(t)
	root := filepath.Join(t.TempDir(), "gone")
	now := time.Now()
	evictAt(t, now.Add(-2*maxUnused), root, map[string]time.Duration{root: 0})
	LoadDiscoveryCache(root, false)
	evictAt(t, now, "/other", nil)
	if !snapshotExists(root) {
		t.Error("a snapshot that was just loaded was evicted")
	}
}

func TestFirstSaveEvicts(t *testing.T) {
	useTempCache(t)
	old, parent := time.Now().Add(-2*maxUnused), t.TempDir()
	first, second := filepath.Join(parent, "1"), filepath.Join(parent, "2")
	evictAt(t, old, first, map[string]time.Duration{first: 0})
	SaveDiscoveryCache("/repos", false, NextDiscoveryCacheSeq(), nil)
	if snapshotExists(first) {
		t.Error("the first save evicted nothing")
	}
	// Later saves, among them the one on quit, only write their own file.
	evictAt(t, old, second, map[string]time.Duration{second: 0})
	SaveDiscoveryCache("/repos", false, NextDiscoveryCacheSeq(), nil)
	if !snapshotExists(second) {
		t.Error("a later save tidied the cache again")
	}
}

const (
	cacheWriters = 4
	cacheSaves   = 10 // all scans together stay below maxSnapshots
)

// saveManyScans saves one scan of its own per round, and one shared by all writers.
func saveManyScans(writer string) {
	for i := range cacheSaves {
		own := fmt.Sprintf("/%s/%d", writer, i)
		SaveDiscoveryCache(own, false, NextDiscoveryCacheSeq(), []RepoInfo{{Path: own, Branch: writer}})
		SaveDiscoveryCache("/shared", false, NextDiscoveryCacheSeq(), []RepoInfo{{Path: "/shared/one", Branch: writer}})
		_ = LoadDiscoveryCache("/shared", false)
	}
}

// expectManyScans checks that no writer lost anything.
func expectManyScans(t *testing.T) {
	t.Helper()
	for w := range cacheWriters {
		for i := range cacheSaves {
			if got := snapshotBranch(fmt.Sprintf("/writer%d/%d", w, i)); got != fmt.Sprintf("writer%d", w) {
				t.Errorf("writer %d, scan %d: branch = %q", w, i, got)
			}
		}
	}
	if got := snapshotBranch("/shared"); !strings.HasPrefix(got, "writer") {
		t.Errorf("shared scan: branch = %q, want a writer's", got)
	}
	if got := snapshotBranch("/legacy"); got != "imported" {
		t.Errorf("legacy scan: branch = %q, want it imported", got)
	}
	entries, err := os.ReadDir(filepath.Join(CacheDir, scansDirName))
	if err != nil {
		t.Fatal(err)
	}
	if want := cacheWriters*cacheSaves + 2; len(entries) != want {
		t.Errorf("files = %d, want %d and no temporary ones", len(entries), want)
	}
	expectMissing(t, filepath.Join(CacheDir, singleFileName))
}

func TestConcurrentSavesInOneProcess(t *testing.T) {
	useTempCache(t)
	writeTestFile(t, filepath.Join(CacheDir, singleFileName), singleFileWith(t, "/legacy", "/shared"))
	var wg sync.WaitGroup
	for w := range cacheWriters {
		wg.Go(func() { saveManyScans(fmt.Sprintf("writer%d", w)) })
	}
	wg.Wait()
	expectManyScans(t)
}

func TestConcurrentSavesInSeveralProcesses(t *testing.T) {
	useTempCache(t)
	writeTestFile(t, filepath.Join(CacheDir, singleFileName), singleFileWith(t, "/legacy", "/shared"))
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for w := range cacheWriters {
		cmd := gitexec.Program(context.Background(), self, "-test.run=^TestHelperProcess$")
		cmd.Env = append(cmd.Env, "FOSSOR_TEST_CACHE_DIR="+CacheDir, fmt.Sprintf("FOSSOR_TEST_WRITER=writer%d", w))
		wg.Go(func() {
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("writer %d: %v\n%s", w, err, out)
			}
		})
	}
	wg.Wait()
	expectManyScans(t)
}

// TestHelperProcess is the other process of TestConcurrentSavesInSeveralProcesses.
func TestHelperProcess(t *testing.T) {
	dir := os.Getenv("FOSSOR_TEST_CACHE_DIR")
	if dir == "" {
		t.Skip("runs only as a helper process")
	}
	old := CacheDir
	CacheDir = dir
	t.Cleanup(func() { CacheDir = old })
	saveManyScans(os.Getenv("FOSSOR_TEST_WRITER"))
}
