package manageview

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/yachiko/fossor/internal/git"
)

// Discarding resets the selected entry to HEAD, in the index and in the working
// tree: paths HEAD has are restored, paths it does not have are removed.

// conflictRefusal explains why a conflicted file is not discarded: HEAD holds
// only one side, and resetting to it would look like a resolution.
const conflictRefusal = "conflict: discard would pick one side; resolve and stage it, or abort"

// askDiscard opens the prompt for the change, or says why it does not apply.
func (m *Model) askDiscard(c git.ChangeInfo) tea.Cmd {
	if isUnmerged(c) {
		m.statusMsg = conflictRefusal
		return nil
	}
	if m.statusMsg == conflictRefusal {
		m.statusMsg = ""
	}
	prompt := discardPrompt(c)
	prompt.accept = func(m *Model) tea.Cmd {
		g, path := m.Git, m.Repo.Path
		return m.capture("discard "+c.DestinationPath, func(ctx context.Context) (string, error) {
			if err := checkDiscard(ctx, g, path, c); err != nil {
				return "", err
			}
			return runSteps(ctx, g, discardCmds(path, c))
		})
	}
	return m.askConfirm(prompt)
}

// discardPrompt says what is lost. The consequence comes before the path, so that
// a narrow terminal cuts the path and the key hint first.
func discardPrompt(c git.ChangeInfo) confirmation {
	_, removed := discardPaths(c)
	staged, unstaged := isChanged(c.Staged), isChanged(c.Unstaged)
	switch {
	case isRename(c):
		return confirmation{verb: "Undo rename and delete new file", target: c.SourcePath + `" → "` + c.DestinationPath}
	case removed != "":
		return confirmation{verb: "Delete new file", target: c.DestinationPath}
	case staged && unstaged:
		return confirmation{verb: "Discard staged and unstaged changes to", target: c.DestinationPath}
	case c.Staged == 'D':
		return confirmation{verb: "Discard staged deletion of", target: c.DestinationPath}
	case c.Unstaged == 'D':
		return confirmation{verb: "Discard deletion of", target: c.DestinationPath}
	case staged:
		return confirmation{verb: "Discard staged changes to", target: c.DestinationPath}
	default:
		return confirmation{verb: "Discard changes to", target: c.DestinationPath}
	}
}

// discardPaths splits the paths of a change into those to restore from HEAD and
// the one to remove, "" for none. The source of a copy is in neither: the copy
// did not change it, and changes of its own are an entry of their own.
func discardPaths(c git.ChangeInfo) (restored []string, removed string) {
	if isRename(c) {
		restored = append(restored, c.SourcePath)
	}
	// An unstaged A, R or C is an intent-to-add entry. HEAD lacks the path unless
	// its deletion is staged as well.
	if isNew(c.Staged) || !isChanged(c.Staged) && isNew(c.Unstaged) {
		return restored, c.DestinationPath
	}
	return append(restored, c.DestinationPath), ""
}

// discardCmds restores before it removes: if the first command fails, the new
// file is still there, and if the second fails, HEAD's file is back. Submodules
// are never entered, whatever submodule.recurse says.
func discardCmds(repoPath string, c git.ChangeInfo) []*exec.Cmd {
	restored, removed := discardPaths(c)
	var cmds []*exec.Cmd
	if len(restored) > 0 {
		cmds = append(cmds, gitPathCmd(repoPath, []string{"checkout", "-q", "--no-recurse-submodules", "HEAD"}, restored...))
	}
	if removed != "" {
		cmds = append(cmds, gitPathCmd(repoPath, []string{"rm", "-q", "-f"}, removed))
	}
	return cmds
}

// checkDiscard refuses when discarding would touch more than the change the user
// confirmed. Git does not: checkout replaces whatever is in the way of a path,
// including untracked files and whole directories, and rm deletes through links
// and removes nested repositories.
func checkDiscard(ctx context.Context, g git.Git, repoPath string, c git.ChangeInfo) error {
	changes, err := g.GetChanges(ctx, repoPath)
	if err != nil {
		return err
	}
	if !slices.Contains(changes, c) {
		return errors.New("its state changed in the meantime; nothing was done")
	}
	restored, removed := discardPaths(c)
	for _, path := range restored {
		for _, other := range changes {
			if other != c && pathsOverlap(path, other.DestinationPath) {
				return blockedError(path, other.DestinationPath)
			}
		}
		// A file there is the tracked one, unless Git reported the path as gone.
		gone := path == c.SourcePath || c.Staged == 'D' && !isChanged(c.Unstaged)
		blocker, err := findBlocker(repoPath, path, gone)
		if err != nil {
			return err
		}
		if blocker != "" {
			return blockedError(path, blocker)
		}
	}
	if removed == "" {
		return nil
	}
	blocker, err := findBlocker(repoPath, removed, false)
	switch {
	case err != nil:
		return err
	case blocker == removed:
		return fmt.Errorf("%q is a directory; nothing was done", removed)
	case blocker != "":
		return fmt.Errorf("%q replaced the directory of %q; nothing was done", blocker, removed)
	}
	return nil
}

// findBlocker looks for what is on disk in place of the file at path, or "". It
// also sees what git status does not list: ignored files and empty directories.
// Every parent must be a real directory, because Git removes files through a
// link to one. The path itself must be no directory, and missing if gone.
func findBlocker(repoPath, path string, gone bool) (string, error) {
	parts := strings.Split(path, "/")
	for i := range parts {
		prefix := strings.Join(parts[:i+1], "/")
		info, err := os.Lstat(filepath.Join(repoPath, filepath.FromSlash(prefix)))
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		isParent := i < len(parts)-1
		if info.IsDir() != isParent || !isParent && gone {
			return prefix, nil
		}
	}
	return "", nil
}

func blockedError(path, blocker string) error {
	return fmt.Errorf("restoring %q would overwrite %q; nothing was done", path, blocker)
}

// pathsOverlap reports whether a and b are the same or one contains the other.
func pathsOverlap(a, b string) bool {
	a, b = strings.TrimSuffix(a, "/")+"/", strings.TrimSuffix(b, "/")+"/"
	return strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
}

func isRename(c git.ChangeInfo) bool { return c.Staged == 'R' || c.Unstaged == 'R' }

// isUnmerged covers all seven unmerged states of git status.
func isUnmerged(c git.ChangeInfo) bool {
	return c.Staged == 'U' || c.Unstaged == 'U' || c.Staged == c.Unstaged && (c.Staged == 'A' || c.Staged == 'D')
}

func isChanged(status byte) bool { return status != ' ' && status != 0 }

func isNew(status byte) bool { return status == 'A' || status == 'R' || status == 'C' }
