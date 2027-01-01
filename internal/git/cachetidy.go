package git

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

const (
	// maxSnapshots bounds the cache's size and the work of tidying it. It is far more
	// than the directories anyone scans regularly.
	maxSnapshots = 50
	// missingRootGrace keeps the rows of a directory that does not exist at the
	// moment: it may be on a drive that is not mounted.
	missingRootGrace = 30 * 24 * time.Hour
	// maxUnused is when rows are too old to be worth showing. It also forgets the
	// repository paths of one-off scans.
	maxUnused = 180 * 24 * time.Hour
)

var tidied sync.Map // cache directories that this process has tidied

// tidyCacheOnce does the cache's housekeeping after the first save to dir, which
// was for the scan current. It holds no lock: a root on an unreachable network
// drive can block it for long, and must not block later saves, such as the one
// before Fossor quits.
func tidyCacheOnce(dir string, current scanKey) {
	if _, done := tidied.LoadOrStore(dir, true); done {
		return
	}
	now := time.Now()
	importSingleFile(dir)
	evictSnapshots(dir, current, now)
	removeStaleTemps(dir, now)
	removeStaleTemps(filepath.Join(dir, scansDirName), now)
}

// evictSnapshots removes snapshots unused for maxUnused, those unused for
// missingRootGrace whose root is missing, and the least recently used ones beyond
// maxSnapshots. It never removes current, which this process is using, nor a file of
// a newer version. Only files that it may remove are opened.
func evictSnapshots(dir string, current scanKey, now time.Time) {
	entries, err := os.ReadDir(filepath.Join(dir, scansDirName))
	if err != nil {
		return
	}
	type snapshot struct {
		path string
		used time.Time
	}
	var others []snapshot
	for _, entry := range entries {
		path := filepath.Join(dir, scansDirName, entry.Name())
		if filepath.Ext(path) != ".json" || path == current.path(dir) {
			continue
		}
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() {
			others = append(others, snapshot{path: path, used: info.ModTime()})
		}
	}
	slices.SortFunc(others, func(a, b snapshot) int { return b.used.Compare(a.used) })

	kept := 1 // current
	for _, s := range others {
		unused := now.Sub(s.used)
		if kept < maxSnapshots && unused <= missingRootGrace {
			kept++
			continue
		}
		header := readCacheHeader(s.path)
		if header.Version > cacheVersion ||
			kept < maxSnapshots && unused <= maxUnused && header.Root != "" && !isMissing(header.Root) {
			kept++
			continue
		}
		// Another process may have used it since the directory was read.
		if info, err := os.Lstat(s.path); err == nil && info.ModTime().Equal(s.used) {
			_ = os.Remove(s.path)
		}
	}
}

// isMissing reports whether path certainly does not exist. Other errors, such as a
// denied permission, do not count.
func isMissing(path string) bool {
	_, err := os.Lstat(path)
	return errors.Is(err, fs.ErrNotExist)
}

// singleFileVersion is the last version of the format that kept all scans in
// repositories.json.
const singleFileVersion = 2

type singleFile struct {
	Version int               `json:"version"`
	Entries []singleFileEntry `json:"entries"`
}

type singleFileEntry struct {
	RootDir   string     `json:"root_dir"`
	Recursive bool       `json:"recursive"`
	Repos     []RepoInfo `json:"repos"`
}

func readSingleFile(path string) (singleFile, bool) {
	var file singleFile
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &file) != nil || file.Version != singleFileVersion {
		return singleFile{}, false
	}
	return file, true
}

// loadSingleFile returns the rows that an earlier version saved for key. They are
// needed only on the first start after an upgrade: the first save imports them.
// Roots are compared as written, because resolving all of them would delay start-up.
func loadSingleFile(dir string, key scanKey, spelled string) []RepoInfo {
	file, _ := readSingleFile(filepath.Join(dir, singleFileName))
	for _, root := range []string{spelled, key.root} {
		for _, entry := range file.Entries {
			if entry.RootDir == root && entry.Recursive == key.recursive {
				return respell(entry.Repos, root, spelled)
			}
		}
	}
	return nil
}

// importSingleFile splits repositories.json into snapshot files and removes it. It
// never replaces a snapshot, so it may be interrupted, repeated, and run by several
// processes at once. The file stays if it belongs to a newer version, or if a
// snapshot cannot be written.
//
// That format never forgot anything, nor does it say when an entry was last used. At
// most maxSnapshots entries are imported: those whose root exists, then the ones
// added last.
func importSingleFile(dir string) {
	path := filepath.Join(dir, singleFileName)
	info, err := os.Lstat(path)
	if err != nil || readCacheHeader(path).Version > singleFileVersion {
		return
	}
	file, _ := readSingleFile(path) // without entries if damaged or obsolete
	var existing, missing []singleFileEntry
	for _, entry := range slices.Backward(file.Entries) {
		if isMissing(entry.RootDir) {
			missing = append(missing, entry)
		} else {
			existing = append(existing, entry)
		}
	}
	entries := append(existing, missing...)
	for _, entry := range entries[:min(len(entries), maxSnapshots)] {
		key, spelled := newScanKey(entry.RootDir, entry.Recursive)
		err := writeSnapshot(key.path(dir), key, spelled, entry.Repos, info.ModTime(), publishNew)
		if err != nil && !errors.Is(err, fs.ErrExist) {
			return
		}
	}
	_ = os.Remove(path)
}

// publishNew gives temp its final name unless that exists.
func publishNew(temp, path string) error {
	err := os.Link(temp, path)
	if err == nil || errors.Is(err, fs.ErrExist) {
		return err
	}
	// The file system has no hard links. This check can lose a race, which costs
	// another process the snapshot that it has just saved.
	if _, err := os.Lstat(path); err == nil {
		return fs.ErrExist
	}
	return os.Rename(temp, path)
}
