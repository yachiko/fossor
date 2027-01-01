package ui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/yachiko/fossor/internal/git"
	"github.com/yachiko/fossor/internal/ui/common"
	"github.com/yachiko/fossor/internal/ui/mainscreen"
	"github.com/yachiko/fossor/internal/ui/manageview"
)

type screen int

const (
	screenMain screen = iota
	screenManage
)

// App is the root bubbletea model.
type App struct {
	git           git.Git
	rootDir       string
	recursive     bool
	noFetch       bool
	noAutoRefresh bool
	openCmd       string

	screen      screen
	mainScreen  mainscreen.Model
	manageModel *manageview.Model

	discovering         bool
	discovered          int
	liveRepos           map[string]git.RepoInfo
	localRepos          map[string]git.RepoInfo
	localDone           bool
	cacheDirty          bool
	cacheSavePending    bool
	refreshTotal        int
	refreshDone         int
	spinner             spinner.Model
	appCtx              context.Context
	cancelApp           context.CancelFunc
	cancelCtx           context.CancelFunc
	cancelManage        context.CancelFunc
	cancelled           bool
	coordinator         *git.OperationCoordinator
	manageSession       uint64
	discoveryGeneration uint64
	userUpdateDiscovery map[string]uint64
	discoveryDrained    bool                     // every discovery result has arrived
	unsettled           map[string]bool          // rows whose discovery result needs a follow-up
	remoteOutcomes      map[string]remoteOutcome // fetch or pull behind each row's verification
	remoteReadAt        map[string]time.Time     // when a status read after a successful fetch was applied
	rowUpdatedAt        map[string]time.Time     // when a RepoUpdatedMsg last changed the row
	statusSeq           uint64                   // sequence number of the latest status message
	errorSeq            uint64                   // sequence number of the displayed, unacknowledged error, or 0
	errorInManage       bool                     // whether the open manage view shows that error too
	waitingStatus       *statusMessage           // latest message held back by that error
	bulkBatches         map[uint64]*bulkProgress // unfinished bulk operations by batch

	width  int
	height int
}

// bulkProgress counts the results of one bulk operation received so far.
type bulkProgress struct {
	done   int
	failed []string // names of the repos whose operation failed
}

// NewApp creates the root application model.
const autoRefreshInterval = 30 * time.Second

// cacheSaveDelay coalesces remote refresh results into one cache write. It is a
// variable so that tests need not wait for it.
var cacheSaveDelay = time.Second

// statusClearDelay is how long an auto-clearing status message stays visible.
// It is a variable so that tests need not wait for it.
var statusClearDelay = 3 * time.Second

type cacheSaveMsg struct{}

func NewApp(g git.Git, rootDir string, recursive, noFetch, noAutoRefresh bool, openCmd string) *App {
	s := spinner.New()
	s.Spinner = spinner.Dot
	s.Style = lipgloss.NewStyle().Foreground(common.ColorAccent)

	coordinator := git.NewOperationCoordinator()
	appCtx, cancelApp := context.WithCancel(context.Background())
	a := &App{
		git:                 g,
		rootDir:             rootDir,
		recursive:           recursive,
		noFetch:             noFetch,
		noAutoRefresh:       noAutoRefresh,
		openCmd:             openCmd,
		coordinator:         coordinator,
		mainScreen:          mainscreen.New(g, rootDir, openCmd, coordinator),
		spinner:             s,
		appCtx:              appCtx,
		cancelApp:           cancelApp,
		userUpdateDiscovery: make(map[string]uint64),
		unsettled:           make(map[string]bool),
		remoteOutcomes:      make(map[string]remoteOutcome),
		remoteReadAt:        make(map[string]time.Time),
		rowUpdatedAt:        make(map[string]time.Time),
		bulkBatches:         make(map[uint64]*bulkProgress),
	}
	a.mainScreen.SetContext(appCtx)
	a.mainScreen.SetSpinner(s.View())
	return a
}

func (a *App) Init() tea.Cmd {
	cmds := []tea.Cmd{
		a.startDiscovery(),
		a.spinner.Tick,
	}
	if !a.noAutoRefresh {
		cmds = append(cmds, a.scheduleAutoRefresh())
	}
	return tea.Batch(cmds...)
}

func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		a.width = msg.Width
		a.height = msg.Height
		a.mainScreen.SetSize(msg.Width, msg.Height)
		if a.manageModel != nil {
			a.manageModel.SetSize(msg.Width, msg.Height)
		}
		return a, nil

	case tea.KeyMsg:
		if msg.String() == "ctrl+c" {
			a.flushCache()
			a.cancelled = true
			if a.cancelApp != nil {
				a.cancelApp()
			}
			if a.cancelCtx != nil {
				a.cancelCtx()
			}
			return a, tea.Quit
		}
		if statusCmd := a.acknowledgeError(); statusCmd != nil {
			_, cmd := a.Update(msg) // nothing is left to acknowledge
			return a, tea.Batch(statusCmd, cmd)
		}

	case common.QuitMsg:
		a.flushCache()
		a.cancelled = true
		if a.cancelApp != nil {
			a.cancelApp()
		}
		if a.cancelCtx != nil {
			a.cancelCtx()
		}
		return a, tea.Quit

	case spinner.TickMsg:
		if a.discovering {
			var cmd tea.Cmd
			a.spinner, cmd = a.spinner.Update(msg)
			a.mainScreen.SetSpinner(a.spinner.View())
			return a, cmd
		}

	case common.RepoDiscoveredMsg:
		if msg.FollowUp {
			return a, a.handleRemoteResult(msg)
		}
		return a, a.handleDiscoveryBatch(common.DiscoveryBatchMsg{
			Results: []common.RepoDiscoveredMsg{msg}, DiscoveryGeneration: msg.DiscoveryGeneration, Ch: msg.Ch,
		})

	case common.DiscoveryBatchMsg:
		return a, a.handleDiscoveryBatch(msg)

	case fetchTurnMsg:
		return a, a.handleFetchTurn(msg)

	case cacheSaveMsg:
		a.cacheSavePending = false
		return a, a.saveCacheCmd()

	case common.DiscoveryCompleteMsg:
		if msg.DiscoveryGeneration != a.discoveryGeneration {
			if msg.LocalDone {
				return a, waitForDiscovery(msg.Ch, msg.DiscoveryGeneration)
			}
			return a, nil
		}
		if msg.LocalDone && !a.cancelled {
			a.finishLocalScan()
			if !a.noFetch {
				a.mainScreen.SetProgress(a.refreshStatus())
			}
			return a, tea.Batch(waitForDiscovery(msg.Ch, msg.DiscoveryGeneration), a.saveCacheCmd())
		}
		if msg.Complete {
			if !a.localDone && !a.cancelled {
				a.finishLocalScan()
			}
			a.discoveryDrained = true
			return a, tea.Batch(a.finishScan(), a.saveCacheCmd())
		}

	case common.SwitchToManageMsg:
		if a.cancelManage != nil {
			a.cancelManage()
		}
		a.manageSession++
		manageCtx, cancelManage := context.WithCancel(a.appCtx)
		a.cancelManage = cancelManage
		// The row may have been confirmed since the key press captured msg.Repo.
		repo := msg.Repo.KeepConfirmedDefault(a.mainScreen.Repo(msg.Repo.Path))
		fm := manageview.NewWithCoordinator(a.git, repo, a.mainScreen.Verification(msg.Repo.Path).Actionable(), a.coordinator, a.manageSession)
		fm.SetContext(manageCtx, a.manageSession)
		fm.SetSize(a.width, a.height)
		a.manageModel = &fm
		a.errorInManage = false
		a.screen = screenManage
		return a, fm.Init()

	case common.SwitchToMainMsg:
		// Local-only refresh: manage view actions already touched local state,
		// and no remote interaction is needed for the round-trip back.
		var refreshCmd tea.Cmd
		if a.manageModel != nil {
			refreshCmd = mainscreen.RefreshRepoCmd(a.git, a.manageModel.Repo.Path, false, a.appCtx)
		}
		if a.cancelManage != nil {
			a.cancelManage()
			a.cancelManage = nil
		}
		a.screen = screenMain
		a.manageModel = nil
		return a, refreshCmd

	case common.RepoUpdatedMsg:
		return a, a.handleRepoUpdated(msg)

	case common.OperationResultMsg:
		status := msg.Op + " " + msg.RepoName
		if msg.Err != nil {
			// Errors of git are redacted already; this covers any other source.
			status += ": " + git.RedactCredentials(msg.Err.Error())
		} else {
			status += ": done"
		}
		return a, a.showStatus(statusMessage{text: status, severity: msg.Severity(), autoClear: true})

	case common.BulkOperationTickMsg:
		refreshCmd := a.bulkRefreshCmd(msg)
		if summary, severity, complete := a.countBulkTick(msg); complete {
			return a, tea.Batch(refreshCmd, a.showStatus(statusMessage{text: summary, severity: severity, autoClear: true, mainOnly: true}))
		}
		// Progress, even if this repo failed: the summary reports the failure.
		status := msg.Op + " " + msg.RepoName
		if msg.Err != nil {
			status += " (error)"
		} else {
			status += " done"
		}
		return a, tea.Batch(refreshCmd, a.showStatus(statusMessage{text: status, mainOnly: true}))

	case common.StatusMsg:
		return a, a.showStatus(statusMessage{text: msg.Text, severity: msg.Severity, autoClear: msg.AutoClear})

	case common.StatusClearMsg:
		a.mainScreen.ClearStatus(msg.Seq)
		if a.manageModel != nil {
			a.manageModel.ClearStatus(msg.Seq)
		}
		return a, a.errorExpired(msg.Seq)

	case common.RefreshTickMsg:
		// Periodic background refresh — only when on main screen and not discovering
		if a.screen == screenMain && !a.discovering {
			cmd := a.mainScreen.RefreshSelected(a.git)
			return a, tea.Batch(cmd, a.scheduleAutoRefresh())
		}
		return a, a.scheduleAutoRefresh()
	}

	// Forward to active screen
	switch a.screen {
	case screenMain:
		cmd := a.mainScreen.Update(msg)
		return a, cmd
	case screenManage:
		if a.manageModel != nil {
			if handled, cmd := a.manageModel.HandleInternalMsg(msg); handled {
				// The view locks itself when its own pull or fetch fails. Undo that
				// at once, or keys pressed before the row is updated would be lost.
				if a.mainScreen.Verification(a.manageModel.Repo.Path).Actionable() {
					a.manageModel.SetVerified(true)
				}
				return a, cmd
			}
			cmd := a.manageModel.Update(msg)
			return a, cmd
		}
	}

	return a, nil
}

func (a *App) View() string {
	switch a.screen {
	case screenManage:
		if a.manageModel != nil {
			return a.manageModel.View()
		}
	}
	return a.mainScreen.View()
}

func (a *App) startDiscovery() tea.Cmd {
	a.discoveryGeneration++
	a.discovering = true
	a.discovered = 0
	a.cancelled = false
	a.liveRepos = make(map[string]git.RepoInfo)
	a.localRepos = make(map[string]git.RepoInfo)
	a.localDone = false
	a.cacheDirty = false
	a.refreshTotal = 0
	a.refreshDone = 0
	a.discoveryDrained = false
	a.unsettled = make(map[string]bool)
	a.remoteOutcomes = make(map[string]remoteOutcome)
	a.remoteReadAt = make(map[string]time.Time)
	a.rowUpdatedAt = make(map[string]time.Time)

	ctx, cancel := context.WithCancel(a.appCtx)
	a.cancelCtx = cancel
	cachedRepos := make(map[string]git.RepoInfo)
	a.mainScreen.Batch(func() {
		for _, repo := range git.LoadDiscoveryCache(a.rootDir, a.recursive) {
			cachedRepos[repo.Path] = repo
			a.mainScreen.AddCachedRepo(repo)
		}
	})

	opts := git.DiscoveryOptions{
		RootDir:     a.rootDir,
		Recursive:   a.recursive,
		Git:         a.git,
		Fetch:       !a.noFetch,
		Coordinator: a.coordinator,
		CachedRepos: cachedRepos,
	}

	// The first result can take a while on a large tree or a slow disk.
	a.updateProgress()

	ch := git.Discover(ctx, opts)
	return waitForDiscovery(ch, a.discoveryGeneration)
}

// handleDiscoveryBatch applies discovery results in order, updating the table
// once, and continues with what comes after them. Results of an earlier scan are
// dropped, but still received, so that its workers are not blocked.
func (a *App) handleDiscoveryBatch(msg common.DiscoveryBatchMsg) tea.Cmd {
	var cmds []tea.Cmd
	if msg.DiscoveryGeneration == a.discoveryGeneration {
		a.mainScreen.Batch(func() {
			for _, result := range msg.Results {
				if result.Local {
					a.applyLocalResult(result)
				} else {
					cmds = append(cmds, a.handleRemoteResult(result))
				}
			}
		})
	}
	next := waitForDiscovery(msg.Ch, msg.DiscoveryGeneration)
	if msg.End != nil {
		_, next = a.Update(*msg.End)
	}
	return tea.Batch(append(cmds, next)...)
}

// applyLocalResult shows the local status of a repository found by the scan.
func (a *App) applyLocalResult(msg common.RepoDiscoveredMsg) {
	a.discovered++
	if !a.noFetch {
		a.refreshTotal++
	}
	repo := msg.Repo
	superseded := a.discoverySuperseded(repo.Path, msg.DiscoveryGeneration)
	if superseded {
		// A user action has already read this row, possibly later than
		// this result, so the row and the cache keep that status.
		repo = a.mainScreen.Repo(repo.Path).KeepConfirmedDefault(repo)
	}
	a.storeRow(repo)
	if !superseded || a.mainScreen.Verification(repo.Path) == mainscreen.Unverified {
		if a.noFetch {
			a.mainScreen.SetVerification(repo.Path, mainscreen.Verified)
		} else {
			// Local status is fresh; only ahead/behind await the fetch.
			a.mainScreen.SetVerification(repo.Path, mainscreen.Checking)
		}
	}
	a.syncManageWithRow(repo.Path)
	a.mainScreen.SetProgress(a.scanStatus())
}

// syncManageWithRow passes what the row at path knows about the remote, its
// verification and confirmed default branch, on to the manage view showing it.
func (a *App) syncManageWithRow(path string) {
	if a.manageModel != nil && a.manageModel.Repo.Path == path {
		a.manageModel.UpdateRepo(a.manageModel.Repo.KeepConfirmedDefault(a.mainScreen.Repo(path)))
		a.manageModel.SetVerified(a.mainScreen.Verification(path).Actionable())
	}
}

// discoverySuperseded reports whether a user action on the repository at path
// completed during the given scan, so that the row may be newer than a status
// discovery read. User actions on sibling worktrees do not count: they change
// another checkout, even though their remote operations share a coordinator key.
func (a *App) discoverySuperseded(path string, generation uint64) bool {
	updatedGeneration, ok := a.userUpdateDiscovery[path]
	return ok && updatedGeneration == generation
}

func (a *App) refreshStatus() string {
	return fmt.Sprintf("Refreshing remotes: %d/%d", a.refreshDone, a.refreshTotal)
}

func (a *App) scanStatus() string {
	return fmt.Sprintf("Scanning... (%d repos found; refreshing %d/%d)", a.discovered, a.refreshDone, a.refreshTotal)
}

func (a *App) finishLocalScan() {
	a.localDone = true
	paths := make(map[string]bool, len(a.localRepos))
	for path := range a.localRepos {
		paths[path] = true
	}
	a.mainScreen.Prune(paths)
	a.cacheDirty = true
}

// scheduleCacheSave marks the snapshot dirty and debounces its write. Before
// LocalDone the snapshot is incomplete; finishLocalScan saves it instead.
func (a *App) scheduleCacheSave() tea.Cmd {
	a.cacheDirty = true
	if !a.localDone || a.cacheSavePending {
		return nil
	}
	a.cacheSavePending = true
	return tea.Tick(cacheSaveDelay, func(time.Time) tea.Msg {
		return cacheSaveMsg{}
	})
}

// saveCacheCmd snapshots a dirty, complete local scan and writes it off the
// Update goroutine.
func (a *App) saveCacheCmd() tea.Cmd {
	if !a.cacheDirty || !a.localDone {
		return nil
	}
	a.cacheDirty = false
	repos := make([]git.RepoInfo, 0, len(a.localRepos))
	for _, repo := range a.localRepos {
		repos = append(repos, repo)
	}
	root, recursive, seq := a.rootDir, a.recursive, git.NextDiscoveryCacheSeq()
	return func() tea.Msg {
		git.SaveDiscoveryCache(root, recursive, seq, repos)
		return nil
	}
}

// flushCache writes pending refresh results synchronously before exit.
func (a *App) flushCache() {
	if cmd := a.saveCacheCmd(); cmd != nil {
		cmd()
	}
}

// countBulkTick records one bulk result. When it is the last of its batch to
// arrive, the batch is released and its summary returned.
func (a *App) countBulkTick(msg common.BulkOperationTickMsg) (summary string, severity common.Severity, complete bool) {
	progress := a.bulkBatches[msg.Batch]
	if progress == nil {
		progress = &bulkProgress{}
		a.bulkBatches[msg.Batch] = progress
	}
	progress.done++
	if msg.Err != nil {
		progress.failed = append(progress.failed, msg.RepoName)
	}
	if progress.done < msg.Total {
		return "", common.Info, false
	}
	delete(a.bulkBatches, msg.Batch)
	if len(progress.failed) > 0 {
		severity = common.Error
	}
	return progress.summary(msg.Op), severity, true
}

// maxFailedNames caps the failed repos named in a bulk summary, which has to
// fit on the single message line of the status bar.
const maxFailedNames = 3

// summary reports the outcome of a finished bulk operation.
func (p *bulkProgress) summary(op string) string {
	text := fmt.Sprintf("Bulk %s complete: %d ok", op, p.done-len(p.failed))
	if len(p.failed) == 0 {
		return text
	}
	names := slices.Sorted(slices.Values(p.failed))
	more := ""
	if extra := len(names) - maxFailedNames; extra > 0 {
		names = names[:maxFailedNames]
		more = fmt.Sprintf(", +%d more", extra)
	}
	return fmt.Sprintf("%s, %d failed (%s%s)", text, len(p.failed), strings.Join(names, ", "), more)
}

// bulkRefreshCmd re-reads the repo a bulk operation finished on, or returns nil
// if the repo has left the list. Commands run on their own goroutines while
// Update re-sorts the repo list in place, so everything the command needs is
// resolved here. Like their single-repo counterparts, pull and fetch decide the
// row's verification state; switch is local and leaves it alone.
func (a *App) bulkRefreshCmd(msg common.BulkOperationTickMsg) tea.Cmd {
	if !a.mainScreen.HasRepo(msg.Path) {
		return nil
	}
	g, ctx, path := a.git, a.appCtx, msg.Path
	remote := msg.Op == "pull" || msg.Op == "fetch"
	verified, remoteError := remote && msg.Err == nil, remote && msg.Err != nil
	return func() tea.Msg {
		readAt := time.Now()
		updated, _ := g.GetRepoInfo(ctx, path)
		return common.RepoUpdatedMsg{Repo: updated, Verified: verified, RemoteError: remoteError, Err: msg.Err, Revision: msg.Revision, ReadAt: readAt, Source: common.RepoUpdateUserAction}
	}
}

func (a *App) scheduleAutoRefresh() tea.Cmd {
	return tea.Tick(autoRefreshInterval, func(time.Time) tea.Msg {
		return common.RefreshTickMsg{}
	})
}

// statusMessage is a transient message for the status bar.
type statusMessage struct {
	text      string
	severity  common.Severity
	autoClear bool // errors clear in any case
	mainOnly  bool // not shown in the manage view
}

// showStatus is the only place that shows transient messages, on the main
// screen and, if it is open, the manage view. It returns the command that clears
// the message, if any.
//
// A message replaces the one before, except that an informational message never
// takes the place of an error that the user has not had a chance to react to. It
// waits until the error clears or a key press acknowledges it. Only the latest
// waiting message is kept, and a newer error drops it.
func (a *App) showStatus(msg statusMessage) tea.Cmd {
	isError := msg.severity == common.Error
	if a.errorSeq != 0 && !isError {
		a.waitingStatus = &msg
		return nil
	}
	a.statusSeq++
	a.errorSeq, a.waitingStatus = 0, nil
	inManage := a.manageModel != nil && !msg.mainOnly
	if isError {
		a.errorSeq, a.errorInManage = a.statusSeq, inManage
	}
	a.mainScreen.SetStatus(msg.text, a.statusSeq)
	if inManage {
		a.manageModel.SetStatus(msg.text, a.statusSeq)
	}
	if !msg.autoClear && !isError {
		return nil
	}
	return a.scheduleClearStatus()
}

// errorExpired ends the protection of the error shown with seq. It does nothing
// if seq is not the protected error.
func (a *App) errorExpired(seq uint64) tea.Cmd {
	if seq != a.errorSeq {
		return nil
	}
	return a.releaseError()
}

// acknowledgeError ends the protection of an error on a key press, if the active
// screen shows it. The error itself stays until it is replaced or its time ends.
func (a *App) acknowledgeError() tea.Cmd {
	if a.screen == screenManage && !a.errorInManage {
		return nil
	}
	return a.releaseError()
}

// releaseError lets informational messages replace the error, if there is one,
// and shows the one that waited for it.
func (a *App) releaseError() tea.Cmd {
	a.errorSeq = 0
	if a.waitingStatus == nil {
		return nil
	}
	return a.showStatus(*a.waitingStatus)
}

// scheduleClearStatus clears the latest status message after statusClearDelay,
// unless another message has replaced it by then.
func (a *App) scheduleClearStatus() tea.Cmd {
	seq := a.statusSeq
	return tea.Tick(statusClearDelay, func(time.Time) tea.Msg {
		return common.StatusClearMsg{Seq: seq}
	})
}

// maxDiscoveryBatch bounds the results delivered in one message, so that applying
// them does not delay key presses noticeably.
const maxDiscoveryBatch = 256

// waitForDiscovery waits for the next discovery result and returns it as a
// message, together with all others that are already queued.
func waitForDiscovery(ch <-chan git.DiscoveryResult, generation uint64) tea.Cmd {
	return func() tea.Msg { return receiveDiscovery(ch, generation, maxDiscoveryBatch) }
}

// receiveDiscovery blocks only for the first result. A batch ends early at the
// end of the local scan or of discovery. Something received alone is returned as
// its own message.
func receiveDiscovery(ch <-chan git.DiscoveryResult, generation uint64, limit int) tea.Msg {
	batch := common.DiscoveryBatchMsg{DiscoveryGeneration: generation, Ch: ch}
	result, ok := <-ch
	for queued := true; queued; {
		switch {
		case !ok:
			batch.End = &common.DiscoveryCompleteMsg{Complete: true, DiscoveryGeneration: generation}
		case result.LocalDone:
			batch.End = &common.DiscoveryCompleteMsg{LocalDone: true, DiscoveryGeneration: generation, Ch: ch}
		default:
			batch.Results = append(batch.Results, common.RepoDiscoveredMsg{Repo: result.Repo, FetchErr: result.FetchErr, Path: result.Path, Skipped: result.Skipped, Revision: result.Revision, DiscoveryGeneration: generation, Local: result.Local, Ch: ch})
		}
		if batch.End != nil || len(batch.Results) >= limit {
			break
		}
		select {
		case result, ok = <-ch:
		default:
			queued = false
		}
	}
	switch {
	case len(batch.Results) == 0:
		return *batch.End
	case len(batch.Results) == 1 && batch.End == nil:
		return batch.Results[0]
	}
	return batch
}
