package git

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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
	if info, err := os.Stat(newScanKey("/b", false).path(CacheDir)); err != nil || !info.ModTime().Equal(used) {
		t.Errorf("imported snapshot = %v, %v; want the single file's time %v", info, err, used)
	}
	for root, want := range map[string]string{"/a": "new", "/b": "imported", "/c": "imported"} {
		if got := snapshotBranch(root); got != want {
			t.Errorf("%s = %q, want %q", root, got, want)
		}
	}

	// A removed snapshot stays removed.
	if err := os.Remove(newScanKey("/b", false).path(CacheDir)); err != nil {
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

const (
	cacheWriters = 4
	cacheSaves   = 10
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
