package git

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// cacheVersion changes only when older snapshots would be misread. Added
	// RepoInfo fields need no bump if their zero value is safe, as for LastFetchedAt:
	// a row without it is fetched. Every version must write "version" before "repos",
	// which is how older ones recognize that a file is not theirs to replace.
	cacheVersion = 3
	scansDirName = "scans"
)

var (
	cacheMu   sync.Mutex
	cacheSeq  atomic.Uint64
	savedSeqs = make(map[string]uint64) // by snapshot file
)

// snapshotFile is the content of one file in the scans directory: the rows of the
// last complete scan of one root in one mode. ScannedAs is how the user spelled
// Root, which the paths of the rows start with. The time of its last use is the
// file's modification time.
//
// Each scan has its own file so that Fossor processes running at the same time
// never rewrite each other's rows. Processes with the same scan replace the whole
// snapshot, and the last one wins.
type snapshotFile struct {
	Version   int        `json:"version"`
	Root      string     `json:"root"`
	Recursive bool       `json:"recursive"`
	ScannedAs string     `json:"scanned_as"`
	Repos     []RepoInfo `json:"repos"`
}

// scanKey identifies a snapshot. Its root is absolute and free of symbolic links,
// so every spelling of a directory shares one snapshot, and a link that now points
// elsewhere does not show the rows of its old target.
type scanKey struct {
	root      string
	recursive bool
}

// newScanKey also returns root as discovery spells it: absolute, but with its
// links, because that is the path the user chose to see.
func newScanKey(root string, recursive bool) (key scanKey, spelled string) {
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	key = scanKey{root: root, recursive: recursive}
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		key.root = resolved
	}
	return key, root
}

// respell makes rows scanned as from look like a scan of to, another spelling of
// the same directory. Discovery matches cached rows by path: with the old spelling,
// each repository would be shown twice until the scan ends, and fetched again.
func respell(rows []RepoInfo, from, to string) []RepoInfo {
	if from == to {
		return rows
	}
	below := strings.TrimSuffix(from, string(filepath.Separator)) + string(filepath.Separator)
	for i, row := range rows {
		if row.Path == from {
			rows[i].Path, rows[i].Name = to, pathBaseName(to)
		} else if rest, ok := strings.CutPrefix(row.Path, below); ok {
			rows[i].Path = filepath.Join(to, rest)
		}
	}
	return rows
}

// path names the snapshot file within a cache directory. Roots are hashed because
// they can be longer than a file name may be.
func (k scanKey) path(dir string) string {
	sum := sha256.Sum256([]byte(strconv.FormatBool(k.recursive) + "\x00" + k.root))
	return filepath.Join(dir, scansDirName, hex.EncodeToString(sum[:16])+".json")
}

// LoadDiscoveryCache returns the last complete snapshot for this scan scope.
// Cache failures are intentionally invisible to callers.
func LoadDiscoveryCache(root string, recursive bool) []RepoInfo {
	dir, err := openCacheDir()
	if err != nil {
		return nil
	}
	key, spelled := newScanKey(root, recursive)
	path := key.path(dir)
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return loadSingleFile(dir, key, spelled)
	}
	var snapshot snapshotFile
	if err != nil || json.Unmarshal(b, &snapshot) != nil || snapshot.Version != cacheVersion ||
		snapshot.Root != key.root || snapshot.Recursive != key.recursive {
		return nil
	}
	now := time.Now()
	_ = os.Chtimes(path, now, now) // used now, see evictSnapshots
	return respell(snapshot.Repos, snapshot.ScannedAs, spelled)
}

// NextDiscoveryCacheSeq orders snapshots within this process. Take it when the
// snapshot is built, not when it is written.
func NextDiscoveryCacheSeq() uint64 {
	return cacheSeq.Add(1)
}

// SaveDiscoveryCache atomically replaces the completed snapshot for this scope.
// seq comes from NextDiscoveryCacheSeq; a snapshot older than one this process
// already wrote for the scope is dropped, so concurrent saves never regress.
//
// The first save of a process also tidies the cache directory, so it must not run
// on the UI goroutine.
func SaveDiscoveryCache(root string, recursive bool, seq uint64, repos []RepoInfo) {
	dir, err := cacheDir()
	if err != nil {
		return
	}
	key, spelled := newScanKey(root, recursive)
	saveSnapshot(dir, key, spelled, seq, repos)
	tidyCacheOnce(dir, key)
}

func saveSnapshot(dir string, key scanKey, spelled string, seq uint64, repos []RepoInfo) {
	path := key.path(dir)
	cacheMu.Lock()
	defer cacheMu.Unlock()
	if seq <= savedSeqs[path] || readCacheHeader(path).Version > cacheVersion {
		return
	}
	if writeSnapshot(path, key, spelled, repos, time.Time{}, os.Rename) == nil {
		savedSeqs[path] = seq
	}
}

func writeSnapshot(path string, key scanKey, spelled string, repos []RepoInfo, used time.Time, publish func(temp, path string) error) error {
	// Errors are process-local values and cannot be reliably round-tripped as JSON.
	// Retain the status and all display data, but omit them from persisted rows.
	cachedRepos := append([]RepoInfo(nil), repos...)
	for i := range cachedRepos {
		cachedRepos[i].Error = nil
	}
	b, err := json.Marshal(snapshotFile{
		Version: cacheVersion, Root: key.root, Recursive: key.recursive, ScannedAs: spelled, Repos: cachedRepos,
	})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return writeFileAtomically(path, used, publish, func(w io.Writer) error {
		_, err := w.Write(b)
		return err
	})
}
