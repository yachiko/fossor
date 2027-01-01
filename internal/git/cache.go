package git

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

// cacheVersion changes only when older entries would be misread. Added RepoInfo
// fields need no bump if their zero value is safe, as for LastFetchedAt: a row
// without it is fetched.
const cacheVersion = 2

var (
	cacheMu   sync.Mutex
	cacheSeq  atomic.Uint64
	savedSeqs = make(map[cacheScope]uint64)
)

type cacheScope struct {
	path      string
	root      string
	recursive bool
}

type discoveryCache struct {
	Version int                   `json:"version"`
	Entries []discoveryCacheEntry `json:"entries"`
}

type discoveryCacheEntry struct {
	RootDir   string     `json:"root_dir"`
	Recursive bool       `json:"recursive"`
	Repos     []RepoInfo `json:"repos"`
}

// LoadDiscoveryCache returns the last complete snapshot for this scan scope.
// Cache failures are intentionally invisible to callers.
func LoadDiscoveryCache(root string, recursive bool) []RepoInfo {
	dir, err := openCacheDir()
	if err != nil {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(dir, singleFileName))
	if err != nil {
		return nil
	}
	var cache discoveryCache
	if json.Unmarshal(b, &cache) != nil || cache.Version != cacheVersion {
		return nil
	}
	for _, entry := range cache.Entries {
		if entry.RootDir == root && entry.Recursive == recursive {
			return entry.Repos
		}
	}
	return nil
}

// NextDiscoveryCacheSeq orders snapshots within this process. Take it when the
// snapshot is built, not when it is written.
func NextDiscoveryCacheSeq() uint64 {
	return cacheSeq.Add(1)
}

// SaveDiscoveryCache atomically replaces the completed snapshot for this scope.
// seq comes from NextDiscoveryCacheSeq; a snapshot older than one this process
// already wrote for the scope is dropped, so concurrent saves never regress.
func SaveDiscoveryCache(root string, recursive bool, seq uint64, repos []RepoInfo) {
	dir, err := cacheDir()
	if err != nil {
		return
	}
	path := filepath.Join(dir, singleFileName)
	cacheMu.Lock()
	defer cacheMu.Unlock()
	scope := cacheScope{path: path, root: root, recursive: recursive}
	if seq <= savedSeqs[scope] {
		return
	}
	var cache discoveryCache
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &cache)
	}
	if cache.Version != cacheVersion {
		cache = discoveryCache{Version: cacheVersion}
	}
	// Errors are process-local values and cannot be reliably round-tripped as JSON.
	// Retain the status and all display data, but omit them from persisted rows.
	cachedRepos := append([]RepoInfo(nil), repos...)
	for i := range cachedRepos {
		cachedRepos[i].Error = nil
	}
	entry := discoveryCacheEntry{RootDir: root, Recursive: recursive, Repos: cachedRepos}
	found := false
	for i := range cache.Entries {
		if cache.Entries[i].RootDir == root && cache.Entries[i].Recursive == recursive {
			cache.Entries[i] = entry
			found = true
		}
	}
	if !found {
		cache.Entries = append(cache.Entries, entry)
	}
	b, err := json.Marshal(cache)
	if err != nil || os.MkdirAll(dir, 0700) != nil {
		return
	}
	if writeFileAtomically(path, time.Time{}, os.Rename, func(w io.Writer) error {
		_, err := w.Write(b)
		return err
	}) == nil {
		savedSeqs[scope] = seq
	}
}
