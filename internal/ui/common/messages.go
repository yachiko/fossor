package common

import (
	"time"

	"github.com/yachiko/fossor/internal/git"
)

// RepoUpdateSource identifies the operation that produced repository metadata.
type RepoUpdateSource int

const (
	RepoUpdateRefresh RepoUpdateSource = iota
	RepoUpdateDiscovery
	RepoUpdateUserAction
)

// RepoDiscoveredMsg is sent when a repo is discovered during scanning.
// It carries the channel so the listener can re-subscribe.
type RepoDiscoveredMsg struct {
	Repo                git.RepoInfo
	FetchErr            error
	Path                string
	Skipped             bool
	Revision            uint64
	DiscoveryGeneration uint64
	Local               bool
	FollowUp            bool      // completes an earlier remote result that a user action overtook; Ch is nil
	ReadAt              time.Time // when a follow-up started reading the status
	Ch                  <-chan git.DiscoveryResult
}

// DiscoveryBatchMsg delivers several discovery results that were queued at the
// same time, in the order they were sent.
type DiscoveryBatchMsg struct {
	Results             []RepoDiscoveredMsg
	End                 *DiscoveryCompleteMsg // what followed the results, if that was not another result
	DiscoveryGeneration uint64
	Ch                  <-chan git.DiscoveryResult
}

// DiscoveryCompleteMsg is sent when repo discovery finishes.
type DiscoveryCompleteMsg struct {
	Complete            bool
	LocalDone           bool
	DiscoveryGeneration uint64
	Ch                  <-chan git.DiscoveryResult
}

// RepoUpdatedMsg is sent after a repo operation completes (pull, fetch, etc).
type RepoUpdatedMsg struct {
	Repo        git.RepoInfo
	Verified    bool
	RemoteError bool
	Err         error     // failure behind RemoteError; nil if unknown
	Revision    uint64    // coordinator revision of the remote operation; zero if unknown
	ReadAt      time.Time // when reading the status started; zero if unknown
	Source      RepoUpdateSource
}

// OperationResultMsg carries the result of a git operation for display.
type OperationResultMsg struct {
	RepoName string
	Op       string
	Output   string
	Err      error
}

// Severity returns the severity the result is displayed with.
func (m OperationResultMsg) Severity() Severity {
	if m.Err != nil {
		return Error
	}
	return Info
}

// BulkOperationTickMsg is sent once for each repo of a bulk operation. Ticks of
// one batch may be delivered in any order, so the receiver counts them up to
// Total to find out when the batch is complete.
type BulkOperationTickMsg struct {
	Batch    uint64 // identifies the bulk operation this tick belongs to
	Total    int    // number of ticks in the batch
	RepoName string
	Path     string
	Op       string
	Err      error
	Revision uint64 // coordinator revision of a pull or fetch
}

// StatusClearMsg clears the status message it was scheduled for after a delay.
// It has no effect on a screen that shows another message by then.
type StatusClearMsg struct {
	Seq uint64 // sequence number the message was shown with
}

// SwitchToManageMsg requests navigation to the manage screen.
type SwitchToManageMsg struct {
	Repo git.RepoInfo
}

// SwitchToMainMsg requests navigation back to the main screen.
type SwitchToMainMsg struct{}

// QuitMsg requests an application-level shutdown so active background work is canceled.
type QuitMsg struct{}

// Severity ranks transient status messages. While an Error is within its display
// time, an Info message waits for it to clear instead of replacing it.
type Severity int

const (
	Info  Severity = iota // progress and successful results
	Error                 // something failed, wholly or partly
)

// StatusMsg sets a transient status message in the status bar.
type StatusMsg struct {
	Text      string
	AutoClear bool     // if true, message auto-clears after a few seconds
	Severity  Severity // an Error always auto-clears
}

// RefreshTickMsg triggers a periodic background refresh of visible repos.
type RefreshTickMsg struct{}
