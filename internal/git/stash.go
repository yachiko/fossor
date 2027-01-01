package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// A stash is identified by its commit. stash@{n} is only its position, which
// every push, pop and drop shifts, so a position read earlier may name another
// stash by the time it is used.
//
// Git applies and shows a stash by commit, but drops one only by position:
// there is no command, and no lock a caller could hold, that ties a drop to a
// commit. DropStash therefore looks the position up right before the drop and
// checks afterwards which commit Git reports as dropped. When another process
// changed the list between those two steps, the stash that was dropped instead
// is stored again, so losing that race costs nothing but its place in the list.
// The commit still exists then: dropping removes only the reflog entry.
//
// What remains is the moment inside `git stash drop` itself between resolving
// stash@{n} and locking the reflog. It exists for every user of that command
// and cannot be closed from outside Git.
//
// The commands that change something take no context: one killed halfway could
// leave a partly applied stash, or a wrong drop that was not undone.

// ErrStashChanged reports a stash that is no longer in the list, or a list that
// another process was changing at the same moment.
var ErrStashChanged = errors.New("stash changed outside fossor")

// ApplyStash applies the stash with the given commit to the working tree and
// keeps it. It fails with ErrStashChanged when the stash is not in the list.
func (g *ExecGit) ApplyStash(ctx context.Context, path, commit string) error {
	// The commit of a dropped stash can still be applied, so check the list.
	if _, err := g.stashRef(ctx, path, commit); err != nil {
		return err
	}
	_, err := changeStash(path, "apply", commit)
	return err
}

// PopStash applies the stash with the given commit and then drops it. Like
// `git stash pop`, it keeps the stash when applying it fails or conflicts.
func (g *ExecGit) PopStash(ctx context.Context, path, commit string) error {
	if err := g.ApplyStash(ctx, path, commit); err != nil {
		if errors.Is(err, ErrStashChanged) {
			return err
		}
		return fmt.Errorf("stash kept: %w", err)
	}
	if err := g.DropStash(ctx, path, commit); err != nil {
		return fmt.Errorf("stash applied but not dropped: %w", err)
	}
	return nil
}

// DropStash drops the stash with the given commit, wherever it is in the list
// by now. It fails with ErrStashChanged, leaving every stash in the list, when
// that stash is gone or the list changed during the drop.
func (g *ExecGit) DropStash(ctx context.Context, path, commit string) error {
	ref, err := g.stashRef(ctx, path, commit)
	if err != nil {
		return err
	}
	return dropStashAt(path, ref, commit)
}

// stashRef returns the current position of a stash.
func (g *ExecGit) stashRef(ctx context.Context, path, commit string) (string, error) {
	stashes, err := g.GetStashes(ctx, path)
	if err != nil {
		return "", err
	}
	for _, s := range stashes {
		if s.Commit == commit {
			return s.Ref, nil
		}
	}
	return "", ErrStashChanged
}

// droppedCommit matches the end of "Dropped stash@{0} (<commit>)". The words
// before it are translated.
var droppedCommit = regexp.MustCompile(`\(([0-9a-f]{40,64})\)\s*$`)

// dropStashAt drops ref and puts the stash back if it was not commit.
func dropStashAt(path, ref, commit string) error {
	out, err := changeStash(path, "drop", ref)
	if err != nil {
		return err
	}
	match := droppedCommit.FindStringSubmatch(out)
	if match == nil {
		return fmt.Errorf("cannot tell which stash was dropped: %q", strings.TrimSpace(out))
	}
	dropped := match[1]
	if dropped == commit {
		return nil
	}
	if err := restoreStash(path, dropped); err != nil {
		return fmt.Errorf("dropped the wrong stash, restore it with `git stash store %s`: %w", dropped, err)
	}
	return ErrStashChanged
}

// restoreStash puts a dropped stash back on top of the list. Its commit subject
// is the message that `git stash push` gave the entry.
func restoreStash(path, commit string) error {
	message, err := runForeground(path, "show", "-s", "--format=%s", commit)
	if err != nil {
		return err
	}
	_, err = changeStash(path, "store", "-m", strings.TrimSpace(message), commit)
	return err
}

func changeStash(path string, args ...string) (string, error) {
	return runForeground(path, append([]string{"stash"}, args...)...)
}

// runForeground runs Git to completion in the terminal's process group, so that
// Ctrl+C reaches it while the TUI is suspended. Of what Git printed
// to stderr, an error keeps the first line: it is shown on a single one.
func runForeground(path string, args ...string) (string, error) {
	cmd := Command(path, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if reason, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n"); reason != "" {
			err = fmt.Errorf("%s: %w", reason, err)
		}
		return "", err
	}
	return stdout.String(), nil
}
