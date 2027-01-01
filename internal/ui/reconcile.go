package ui

import (
	"context"
	"errors"
	"fmt"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/yachiko/fossor/internal/git"
	"github.com/yachiko/fossor/internal/ui/common"
	"github.com/yachiko/fossor/internal/ui/mainscreen"
)

// A user action can overtake the discovery refresh of a repository: the refresh
// is skipped, or its status was read before the action changed the checkout.
// This file settles such rows, so that every row ends up with a status read
// after its latest known fetch and with the outcome of that fetch.

// fetchRetryDelay separates waiting for the operation that pre-empted a
// discovery fetch from deciding whether the fetch is still needed. It lets the
// operation's own result arrive first and keeps a retry from spinning. It is a
// variable so that tests need not wait for it.
var fetchRetryDelay = 200 * time.Millisecond

// defaultBranchTTL mirrors how long discovery trusts a default branch that was
// confirmed against the remote.
const defaultBranchTTL = 24 * time.Hour

// remoteOutcome identifies the fetch or pull a row's verification reflects.
type remoteOutcome struct {
	revision uint64 // coordinator revision; an upper bound if the operation did not report one
	user     bool
}

// fetchTurnMsg reports that a skipped discovery fetch had its turn in the
// coordinator, or that it was pre-empted again while waiting for it.
type fetchTurnMsg struct {
	path       string
	generation uint64
	ran        bool
}

// handleRemoteResult processes a remote discovery result or a follow-up to one.
// A result counts as done only once its row needs no further follow-up.
func (a *App) handleRemoteResult(msg common.RepoDiscoveredMsg) tea.Cmd {
	if msg.FollowUp && msg.DiscoveryGeneration != a.discoveryGeneration {
		return nil
	}
	var saveCmd tea.Cmd
	if !msg.Skipped {
		saveCmd = a.scheduleCacheSave()
	}
	followUp := a.applyRemoteResult(msg)
	var finishCmd tea.Cmd
	switch {
	case msg.FollowUp && followUp == nil:
		finishCmd = a.settle(msg.Path)
	case !msg.FollowUp && followUp == nil:
		a.refreshDone++
	case !msg.FollowUp:
		a.unsettled[msg.Path] = true
	}
	a.updateProgress()
	return tea.Batch(followUp, saveCmd, finishCmd)
}

// applyRemoteResult merges a remote result into its row and returns the command
// that is still needed before the row is settled, if any.
func (a *App) applyRemoteResult(msg common.RepoDiscoveredMsg) tea.Cmd {
	path := msg.Path
	if msg.Skipped {
		// A user fetch or pull has answered what the skipped fetch was for.
		if a.remoteOutcomes[path].user || a.stopped() {
			return nil
		}
		return a.awaitFetchTurn(path)
	}

	outcome := remoteOutcome{revision: msg.Revision}
	row := a.mainScreen.Repo(path)
	if a.snapshotOvertaken(msg) {
		// The row was read after a user action that the snapshot may not have
		// seen. Only what the remote said about the repository is still valid.
		a.storeRow(row.KeepConfirmedDefault(msg.Repo))
		if msg.FetchErr == nil {
			a.syncManageWithRow(path)
			return a.rereadRow(path, msg.Revision)
		}
	} else {
		a.storeRow(msg.Repo.KeepConfirmedDefault(row))
		if msg.FetchErr == nil {
			a.remoteReadAt[path] = time.Now()
		}
	}
	a.applyOutcome(path, outcome, msg.FetchErr != nil, msg.FetchErr)
	a.syncManageWithRow(path)
	return nil
}

// snapshotOvertaken reports whether the row may have been updated after the
// status in msg was read. Discovery does not say when it read the status, so a
// user action completed at any time during the scan counts.
func (a *App) snapshotOvertaken(msg common.RepoDiscoveredMsg) bool {
	if msg.FollowUp {
		updated, ok := a.rowUpdatedAt[msg.Path]
		return ok && !msg.ReadAt.After(updated)
	}
	return a.discoverySuperseded(msg.Path, msg.DiscoveryGeneration)
}

// applyOutcome sets the verification of the row at path, and err as the reason
// if the operation failed, unless the row already reflects a later fetch or
// pull. Operations on one repository are serialized, so coordinator revisions
// order them. It reports whether the outcome was used.
func (a *App) applyOutcome(path string, outcome remoteOutcome, failed bool, err error) bool {
	if current, ok := a.remoteOutcomes[path]; ok {
		if outcome.revision < current.revision ||
			outcome.revision == current.revision && current.user && !outcome.user {
			return false
		}
	}
	a.remoteOutcomes[path] = outcome
	if failed {
		a.mainScreen.SetRemoteError(path, common.RemoteErrorReason(err))
	} else {
		a.mainScreen.SetVerification(path, mainscreen.Verified)
	}
	return true
}

// handleRepoUpdated applies a status read after a user action or by a
// background refresh.
func (a *App) handleRepoUpdated(msg common.RepoUpdatedMsg) tea.Cmd {
	path := msg.Repo.Path
	userAction := msg.Source == common.RepoUpdateUserAction
	if userAction {
		a.userUpdateDiscovery[path] = a.discoveryGeneration
	} else if msg.Revision > 0 {
		// The row already reflects an operation that ran after this auto-refresh,
		// with a status that was read after that operation.
		if msg.Revision < a.remoteOutcomes[path].revision {
			return nil
		}
		// --no-fetch rows do not claim to know the remote, so a remote that
		// nobody asked to contact must not turn them into errors.
		if a.noFetch {
			msg.Verified, msg.RemoteError = false, false
		}
	}
	a.rowUpdatedAt[path] = time.Now()
	// The update was read locally, possibly before discovery confirmed the
	// default branch, so it is merged with the row as it is now.
	repo := msg.Repo.KeepConfirmedDefault(a.mainScreen.Repo(path))
	a.mainScreen.UpdateRepo(repo)
	if _, scanned := a.localRepos[path]; scanned {
		a.localRepos[path] = repo
		a.cacheDirty = true
	}

	var finishCmd tea.Cmd
	if msg.Verified || msg.RemoteError {
		outcome := remoteOutcome{revision: msg.Revision, user: userAction}
		if outcome.revision == 0 {
			outcome.revision = a.coordinator.Revision(repo.CoordinatorKey())
		}
		if a.applyOutcome(path, outcome, msg.RemoteError, msg.Err) {
			finishCmd = a.settle(path)
		}
	}
	if a.manageModel != nil && a.manageModel.Repo.Path == path {
		a.manageModel.UpdateRepo(repo)
		a.syncManageWithRow(path)
	}

	// A status read before the latest remote result arrived may predate the
	// fetch behind it, and has just replaced the one read after that fetch.
	var rereadCmd tea.Cmd
	if remoteReadAt, ok := a.remoteReadAt[path]; ok && !msg.ReadAt.After(remoteReadAt) && !a.stopped() {
		if msg.ReadAt.IsZero() {
			// Without a read time every later update would look old as well.
			delete(a.remoteReadAt, path)
		}
		rereadCmd = a.rereadRow(path, a.remoteOutcomes[path].revision)
	}
	return tea.Batch(rereadCmd, finishCmd)
}

// handleFetchTurn starts the skipped fetch of a row that still needs it.
func (a *App) handleFetchTurn(msg fetchTurnMsg) tea.Cmd {
	if msg.generation != a.discoveryGeneration || !a.unsettled[msg.path] || a.stopped() {
		return nil
	}
	if !msg.ran {
		return a.awaitFetchTurn(msg.path)
	}
	return a.retryFetch(msg.path)
}

// awaitFetchTurn waits until the user operation that pre-empted the discovery
// fetch of path is over and its result had time to arrive.
func (a *App) awaitFetchTurn(path string) tea.Cmd {
	ctx, coordinator, generation := a.appCtx, a.coordinator, a.discoveryGeneration
	key := a.mainScreen.Repo(path).CoordinatorKey()
	return func() tea.Msg {
		_, ran, _ := coordinator.Run(ctx, key, false, func(context.Context) error { return nil })
		select {
		case <-time.After(fetchRetryDelay):
			return fetchTurnMsg{path: path, generation: generation, ran: ran}
		case <-ctx.Done():
			return nil
		}
	}
}

// retryFetch does what discovery would have done for path had its fetch not
// been skipped: a low-priority fetch, a status read and, when it is due, the
// confirmation of the default branch.
func (a *App) retryFetch(path string) tea.Cmd {
	g, ctx, coordinator, generation := a.git, a.appCtx, a.coordinator, a.discoveryGeneration
	row := a.mainScreen.Repo(path)
	return func() tea.Msg {
		revision, ran, fetchErr := coordinator.Run(ctx, row.CoordinatorKey(), false, func(ctx context.Context) error {
			return git.BackgroundFetch(ctx, g, path)
		})
		if ctx.Err() != nil {
			return nil
		}
		msg := common.RepoDiscoveredMsg{Path: path, Revision: revision, DiscoveryGeneration: generation, FollowUp: true}
		if !ran {
			msg.Skipped = true
			return msg
		}
		readStatus(ctx, g, row, &msg)
		msg.FetchErr = errors.Join(fetchErr, msg.FetchErr)
		if msg.FetchErr == nil && time.Since(row.DefaultBranchCheckedAt) >= defaultBranchTTL {
			confirmed := git.RepoInfo{DefaultBranchCheckedAt: time.Now()}
			branch, err := g.GetRemoteDefaultBranch(ctx, path)
			switch {
			case err == nil:
				confirmed.DefaultBranch = branch
			case errors.Is(err, git.ErrNoRemoteHEAD):
				confirmed.DefaultBranch = msg.Repo.DefaultBranch
			}
			msg.Repo = msg.Repo.KeepConfirmedDefault(confirmed)
		}
		if ctx.Err() != nil {
			return nil
		}
		return msg
	}
}

// rereadRow reads the local status of path again after the successful fetch
// with the given revision.
func (a *App) rereadRow(path string, revision uint64) tea.Cmd {
	g, ctx, generation := a.git, a.appCtx, a.discoveryGeneration
	row := a.mainScreen.Repo(path)
	return func() tea.Msg {
		msg := common.RepoDiscoveredMsg{Path: path, Revision: revision, DiscoveryGeneration: generation, FollowUp: true}
		readStatus(ctx, g, row, &msg)
		if ctx.Err() != nil {
			return nil
		}
		return msg
	}
}

// readStatus reads the local status of row into msg. Like in discovery, a row
// that cannot be read keeps its old status and is reported as failed.
func readStatus(ctx context.Context, g git.Git, row git.RepoInfo, msg *common.RepoDiscoveredMsg) {
	msg.ReadAt = time.Now()
	info, err := g.GetRepoInfo(ctx, row.Path)
	if err != nil {
		info = row
	}
	msg.Repo, msg.FetchErr = info, err
}

// storeRow shows repo and records it for the discovery cache.
func (a *App) storeRow(repo git.RepoInfo) {
	a.liveRepos[repo.Path] = repo
	a.localRepos[repo.Path] = repo
	a.mainScreen.UpdateRepo(repo)
}

// stopped reports whether the scan was cancelled or the application is quitting.
func (a *App) stopped() bool {
	return a.cancelled || a.appCtx.Err() != nil
}

// settle counts the refresh of path as done if it was waiting for a follow-up,
// and completes the scan if it was the last one.
func (a *App) settle(path string) tea.Cmd {
	if !a.unsettled[path] {
		return nil
	}
	delete(a.unsettled, path)
	a.refreshDone++
	a.updateProgress()
	return a.finishScan()
}

// finishScan completes the scan once discovery has delivered every result and
// no row waits for a follow-up.
func (a *App) finishScan() tea.Cmd {
	if !a.discoveryDrained || len(a.unsettled) > 0 && !a.stopped() {
		return nil
	}
	a.discoveryDrained = false
	a.discovering = false
	a.mainScreen.SetProgress("")
	return tea.Batch(
		a.showStatus(statusMessage{text: fmt.Sprintf("Scan complete: %d repos", a.discovered), autoClear: true, mainOnly: true}),
		a.saveCacheCmd(),
	)
}

// updateProgress shows the current counts while the scan is running.
func (a *App) updateProgress() {
	switch {
	case !a.discovering:
	case a.localDone:
		a.mainScreen.SetProgress(a.refreshStatus())
	default:
		a.mainScreen.SetProgress(a.scanStatus())
	}
}
