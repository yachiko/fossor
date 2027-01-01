package manageview

import (
	"context"
	"errors"
	"fmt"
	"slices"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/yachiko/fossor/internal/git"
)

// Stashes are addressed by commit throughout: their stash@{n} is a position
// that other processes shift at any time.

// changeStash runs operation on the stash with the given commit.
func (m *Model) changeStash(action, commit string, operation func(ctx context.Context, path, commit string) error) tea.Cmd {
	path := m.Repo.Path
	return m.capture(action, func(ctx context.Context) (string, error) {
		err := operation(ctx, path, commit)
		if errors.Is(err, git.ErrStashChanged) {
			err = fmt.Errorf("%w: list reloaded", err)
		}
		return "", err
	})
}

func (m *Model) selectedStash() (git.StashInfo, bool) {
	if m.stashCursor < 0 || m.stashCursor >= len(m.stashEntries) {
		return git.StashInfo{}, false
	}
	return m.stashEntries[m.stashCursor], true
}

func (m *Model) stashIndex(commit string) int {
	return slices.IndexFunc(m.stashEntries, func(s git.StashInfo) bool { return s.Commit == commit })
}

// setStashes replaces the list. The selection and an open drop prompt stay on
// their stash when it moved; the prompt closes when its stash is gone.
func (m *Model) setStashes(stashes []git.StashInfo) {
	selected, hadSelection := m.selectedStash()
	m.stashEntries = stashes
	if i := m.stashIndex(selected.Commit); hadSelection && i >= 0 {
		m.stashCursor = i
	}
	m.stashCursor = max(0, min(m.stashCursor, len(stashes)-1))

	if m.mode != modeConfirm || m.confirm.stash == "" {
		return
	}
	if i := m.stashIndex(m.confirm.stash); i >= 0 {
		m.confirm.target = stashLabel(stashes[i])
		return
	}
	m.closeConfirm()
	m.statusMsg = "stash list reloaded: drop cancelled"
}

func stashLabel(s git.StashInfo) string { return s.Ref + ": " + s.Message }
