package git

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Fossor never removes a lock file on its own. Neither the age of a lock nor
// the absence of a process holding it open proves that it is abandoned: Git
// closes index.lock while a commit editor is open, for example. FindLocks and
// RemoveLocks back an explicit, confirmed user action.

// lockFileNames are the lock files looked for directly inside a git dir.
// Every *.lock file under refs/ is considered as well.
var lockFileNames = []string{"index.lock", "HEAD.lock", "packed-refs.lock", "config.lock", "shallow.lock"}

// LockHolder says whether a process has a lock file open.
type LockHolder int

const (
	// LockHolderUnknown means the check could not be made, for example because
	// lsof is not installed.
	LockHolderUnknown LockHolder = iota
	// LockHolderNone means no process was seen with the file open. Git may
	// still logically hold the lock.
	LockHolderNone
	// LockHolderLive means a process has the file open.
	LockHolderLive
)

// LockFile is a lock file as it was when FindLocks saw it.
type LockFile struct {
	Path    string // absolute
	Name    string // relative to the common git dir, e.g. "index.lock"
	ModTime time.Time
	Holder  LockHolder

	info os.FileInfo
}

// LockRemoval is the outcome for one lock: removed when Err is nil, otherwise
// left alone for the reason Err gives.
type LockRemoval struct {
	Lock LockFile
	Err  error
}

// Reasons RemoveLocks leaves a lock alone.
var (
	ErrLockHeld    = errors.New("held by a live process")
	ErrLockChanged = errors.New("changed since the scan")
	ErrLockGone    = errors.New("already gone")
)

// LooksLikeLockError reports whether Git's error text says that it refused to
// run because a lock file already exists. It requires the "File exists" cause:
// "Unable to create '….lock'" is also how Git reports a permission problem, and
// "cannot lock ref" how it reports a ref that moved or a name conflict.
func LooksLikeLockError(s string) bool {
	return strings.Contains(s, "Another git process seems to be running") ||
		strings.Contains(s, ".lock': File exists") ||
		strings.Contains(s, "could not lock config file") && strings.Contains(s, ": File exists")
}

// FindLocks lists the lock files in the repository's git dir and, for a linked
// worktree, in the common git dir. It changes nothing.
func FindLocks(ctx context.Context, repoPath string) ([]LockFile, error) {
	identity, err := NewExecGit().resolveIdentity(ctx, repoPath)
	if err != nil {
		return nil, err
	}
	dirs := []string{identity.gitDir}
	if filepath.Clean(identity.commonDir) != filepath.Clean(identity.gitDir) {
		dirs = append(dirs, identity.commonDir)
	}

	var locks []LockFile
	add := func(path string) error {
		info, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		name, err := filepath.Rel(identity.commonDir, path)
		if err != nil {
			name = path
		}
		locks = append(locks, LockFile{Path: path, Name: name, ModTime: info.ModTime(), info: info})
		return nil
	}
	for _, dir := range dirs {
		for _, name := range lockFileNames {
			if err := add(filepath.Join(dir, name)); err != nil {
				return nil, err
			}
		}
		err := filepath.WalkDir(filepath.Join(dir, "refs"), func(path string, entry fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			if !strings.HasSuffix(entry.Name(), ".lock") {
				return nil
			}
			return add(path)
		})
		if err != nil {
			return nil, err
		}
	}

	for i := range locks {
		locks[i].Holder = lockHolder(ctx, locks[i].Path)
	}
	return locks, ctx.Err()
}

// RemoveLocks deletes locks returned by FindLocks and reports the outcome of
// each, in order. A lock is left alone when a process holds it, or when it is no
// longer the file that FindLocks saw: that one belongs to a newer Git process.
func RemoveLocks(ctx context.Context, repoPath string, locks []LockFile) []LockRemoval {
	results := make([]LockRemoval, 0, len(locks))
	for _, lock := range locks {
		results = append(results, LockRemoval{Lock: lock, Err: removeLock(ctx, repoPath, lock)})
	}
	return results
}

func removeLock(ctx context.Context, repoPath string, lock LockFile) error {
	if lock.Holder == LockHolderLive || lockHolder(ctx, lock.Path) == LockHolderLive {
		return ErrLockHeld
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Compare last, right before removing: the holder check above is slow.
	info, err := os.Lstat(lock.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return ErrLockGone
	}
	if err != nil {
		return err
	}
	if !os.SameFile(lock.info, info) || !info.ModTime().Equal(lock.info.ModTime()) || info.Size() != lock.info.Size() {
		return ErrLockChanged
	}
	if err := os.Remove(lock.Path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ErrLockGone
		}
		return err
	}
	age := time.Since(info.ModTime())
	debugLog("stale-lock cleared repo=%s lock=%s age=%s", repoPath, lock.Path, age.Truncate(time.Millisecond))
	return nil
}

// lockHolder is a variable so that tests do not depend on lsof.
var lockHolder = lsofHolder

// lsofTimeout bounds one check, as lsof can block on an unresponsive mount.
const lsofTimeout = 5 * time.Second

func lsofHolder(ctx context.Context, lock string) LockHolder {
	if _, err := exec.LookPath("lsof"); err != nil {
		return LockHolderUnknown
	}
	ctx, cancel := context.WithTimeout(ctx, lsofTimeout)
	defer cancel()
	// -w drops warnings about unrelated mounts, leaving only errors on stderr.
	cmd := exec.CommandContext(ctx, "lsof", "-w", "-t", lock)
	cmd.WaitDelay = time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if len(bytes.TrimSpace(stdout.Bytes())) > 0 {
		return LockHolderLive
	}
	// lsof exits with 1 both when nothing has the file open and on failure; only
	// the latter writes to stderr.
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 && stderr.Len() == 0 {
		return LockHolderNone
	}
	return LockHolderUnknown
}
