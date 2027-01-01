package git

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	singleFileName = "repositories.json"
	debugLogName   = "debug.log"
	// staleTempAge is the age at which a temporary file cannot belong to a write in
	// progress, which takes milliseconds. A killed process leaves such files.
	staleTempAge = time.Hour
)

// CacheDir is overrideable by tests. An empty value uses the user's cache dir.
var CacheDir string

// cacheDir returns Fossor's cache directory, which also holds the debug log:
// "fossor" below $XDG_CACHE_HOME or ~/.cache on Linux, ~/Library/Caches on macOS
// and %LocalAppData% on Windows.
func cacheDir() (string, error) {
	if CacheDir != "" {
		return CacheDir, nil
	}
	base, err := os.UserCacheDir()
	if err != nil {
		// For example a relative XDG_CACHE_HOME, which the specification says to ignore.
		return legacyCacheDir()
	}
	return filepath.Join(base, "fossor"), nil
}

// legacyCacheDir is where earlier versions kept everything on every platform.
func legacyCacheDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".cache", "fossor"), nil
}

// openCacheDir is cacheDir for the first use in a process. It moves files that an
// earlier version left in the legacy directory.
func openCacheDir() (string, error) {
	dir, err := cacheDir()
	if err != nil || CacheDir != "" {
		return dir, err
	}
	if legacy, err := legacyCacheDir(); err == nil && legacy != dir {
		moveLegacyFiles(legacy, dir)
	}
	return dir, nil
}

// moveLegacyFiles moves the files of earlier versions from legacy to dir and
// removes legacy if nothing else is in it. A file that exists in dir stays as it
// is, and so does its legacy counterpart. Failures leave the legacy file in place
// for the next start.
func moveLegacyFiles(legacy, dir string) {
	info, err := os.Lstat(legacy)
	if err != nil || !info.IsDir() {
		return // nothing there, or a link that the user made
	}
	if current, err := os.Stat(dir); err == nil && os.SameFile(info, current) {
		return
	}
	if _, err := os.Lstat(filepath.Join(legacy, scansDirName)); err == nil {
		// Not left behind: Fossor also runs without XDG_CACHE_HOME and uses it.
		return
	}
	for _, name := range []string{singleFileName, debugLogName, debugLogName + ".1"} {
		from, to := filepath.Join(legacy, name), filepath.Join(dir, name)
		if info, err := os.Lstat(from); err != nil || !info.Mode().IsRegular() {
			continue
		}
		if _, err := os.Lstat(to); !errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if name == singleFileName && readCacheHeader(from).Version > singleFileVersion {
			continue
		}
		if os.MkdirAll(dir, 0700) != nil {
			return
		}
		moveFile(from, to)
	}
	removeStaleTemps(legacy, time.Now())
	_ = os.Remove(legacy) // fails unless empty
}

// moveFile renames a file, or copies it to another file system.
func moveFile(from, to string) {
	if os.Rename(from, to) == nil {
		return
	}
	if copyFile(from, to) == nil {
		_ = os.Remove(from)
	}
}

// copyFile copies a file with its modification time.
func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	return writeFileAtomically(to, info.ModTime(), os.Rename, func(w io.Writer) error {
		_, err := io.Copy(w, in)
		return err
	})
}

// writeFileAtomically writes a private temporary file next to path and hands it to
// publish, os.Rename to replace path. It leaves no temporary file behind. A zero
// modified means now.
//
// It does not sync: after a power failure the file may be damaged, which costs one
// scan without cached rows.
func writeFileAtomically(path string, modified time.Time, publish func(temp, path string) error, write func(io.Writer) error) error {
	temp, err := os.CreateTemp(filepath.Dir(path), tempPrefix+"*") // mode 0600
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(temp.Name()) }()
	err = errors.Join(write(temp), temp.Close())
	if err == nil && !modified.IsZero() {
		err = os.Chtimes(temp.Name(), modified, modified)
	}
	if err != nil {
		return err
	}
	return publish(temp.Name(), path)
}

// tempPrefix starts the names of temporary files, also those of earlier versions.
const tempPrefix = ".repositories-"

// removeStaleTemps removes what killed processes left in dir.
func removeStaleTemps(dir string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), tempPrefix) {
			continue
		}
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() && now.Sub(info.ModTime()) > staleTempAge {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
}

// cacheHeader is what every cache file, of any version, says before its rows.
type cacheHeader struct {
	Version int
	Root    string
}

// readCacheHeader reads a cache file up to its rows. It is zero if the file is
// missing or damaged.
func readCacheHeader(path string) cacheHeader {
	file, err := os.Open(path)
	if err != nil {
		return cacheHeader{}
	}
	defer func() { _ = file.Close() }()
	decoder := json.NewDecoder(file)
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return cacheHeader{}
	}
	var header cacheHeader
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return cacheHeader{}
		}
		var skipped json.RawMessage
		var value any = &skipped
		switch key {
		case "version":
			value = &header.Version
		case "root":
			value = &header.Root
		case "entries", "repos":
			return header
		}
		if decoder.Decode(value) != nil {
			return cacheHeader{}
		}
	}
	return header
}
