package git

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"
)

var tidied sync.Map // cache directories that this process has tidied

// tidyCacheOnce does the cache's housekeeping after the first save to dir. It holds
// no lock: a root on an unreachable network drive can block it for long, and must
// not block later saves, such as the one before Fossor quits.
func tidyCacheOnce(dir string) {
	if _, done := tidied.LoadOrStore(dir, true); done {
		return
	}
	now := time.Now()
	importSingleFile(dir)
	removeStaleTemps(dir, now)
	removeStaleTemps(filepath.Join(dir, scansDirName), now)
}

// singleFileVersion is the last version of the format that kept all scans in
// repositories.json.
const singleFileVersion = 2

type singleFile struct {
	Version int `json:"version"`
	Entries []struct {
		RootDir   string     `json:"root_dir"`
		Recursive bool       `json:"recursive"`
		Repos     []RepoInfo `json:"repos"`
	} `json:"entries"`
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
func importSingleFile(dir string) {
	path := filepath.Join(dir, singleFileName)
	info, err := os.Lstat(path)
	if err != nil || readCacheHeader(path).Version > singleFileVersion {
		return
	}
	file, _ := readSingleFile(path) // without entries if damaged or obsolete
	for _, entry := range file.Entries {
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
