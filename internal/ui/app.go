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
	statusSeq           uint64                   // sequence number of the latest status message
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

// cacheSaveDelay coalesces remote refresh results into one cache write.
const cacheSaveDelay = time.Second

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
		if msg.Local {
			superseded := a.discoverySuperseded(msg.Repo.Path, msg.DiscoveryGeneration)
			a.discovered++
			a.localRepos[msg.Repo.Path] = msg.Repo
			a.liveRepos[msg.Repo.Path] = msg.Repo
			if !superseded {
				a.mainScreen.UpdateRepo(msg.Repo)
				if a.noFetch {
					a.mainScreen.SetVerification(msg.Repo.Path, mainscreen.Verified)
				} else {
					a.refreshTotal++
					// Local status is fresh; only ahead/behind await the fetch.
					a.mainScreen.SetVerification(msg.Repo.Path, mainscreen.Checking)
				}
				a.syncManageWithRow(msg.Repo.Path)
			} else if !a.noFetch {
				a.refreshTotal++
			}
			a.mainScreen.SetProgress(a.scanStatus())
			return a, waitForDiscovery(msg.Ch, msg.DiscoveryGeneration)
		}
		a.refreshDone++
		var saveCmd tea.Cmd
		// Discovery refreshes for sibling worktrees share one coordinator key.
		// A later sibling fetch advances that key's revision but must not discard
		// this checkout's completed status result.
		if !msg.Skipped && !a.discoverySuperseded(msg.Repo.Path, msg.DiscoveryGeneration) {
			a.liveRepos[msg.Repo.Path] = msg.Repo
			a.localRepos[msg.Repo.Path] = msg.Repo
			saveCmd = a.scheduleCacheSave()
			a.mainScreen.UpdateRepo(msg.Repo)
			if msg.FetchErr != nil {
				a.mainScreen.SetVerification(msg.Repo.Path, mainscreen.RemoteError)
			} else {
				a.mainScreen.SetVerification(msg.Repo.Path, mainscreen.Verified)
			}
			a.syncManageWithRow(msg.Repo.Path)
		}
		if a.localDone {
			a.mainScreen.SetProgress(a.refreshStatus())
		} else {
			a.mainScreen.SetProgress(a.scanStatus())
		}
		return a, tea.Batch(waitForDiscovery(msg.Ch, msg.DiscoveryGeneration), saveCmd)

	case cacheSaveMsg:
		a.cacheSavePending = false
		return a, a.saveCacheCmd()

	case common.DiscoveryCompleteMsg:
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
			a.discovering = false
			a.mainScreen.SetProgress("")
			a.showMainStatus(fmt.Sprintf("Scan complete: %d repos", a.discovered))
			return a, tea.Batch(a.scheduleClearStatus(), a.saveCacheCmd())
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
		if msg.Source == common.RepoUpdateUserAction {
			a.userUpdateDiscovery[msg.Repo.Path] = a.discoveryGeneration
		}
		// The update was read locally, possibly before discovery confirmed the
		// default branch, so it is merged with the row as it is now.
		repo := msg.Repo.KeepConfirmedDefault(a.mainScreen.Repo(msg.Repo.Path))
		a.mainScreen.UpdateRepo(repo)
		if msg.RemoteError {
			a.mainScreen.SetVerification(msg.Repo.Path, mainscreen.RemoteError)
		} else if msg.Verified {
			a.mainScreen.SetVerification(msg.Repo.Path, mainscreen.Verified)
		}
		if a.manageModel != nil && a.manageModel.Repo.Path == msg.Repo.Path {
			a.manageModel.UpdateRepo(repo)
			a.syncManageWithRow(msg.Repo.Path)
		}
		return a, nil

	case common.OperationResultMsg:
		status := msg.Op + " " + msg.RepoName
		if msg.Err != nil {
			status += ": " + msg.Err.Error()
		} else {
			status += ": done"
		}
		a.showStatus(status)
		return a, a.scheduleClearStatus()

	case common.BulkOperationTickMsg:
		refreshCmd := a.bulkRefreshCmd(msg)
		if summary, complete := a.countBulkTick(msg); complete {
			a.showMainStatus(summary)
			return a, tea.Batch(refreshCmd, a.scheduleClearStatus())
		}
		status := msg.Op + " " + msg.RepoName
		if msg.Err != nil {
			status += " (error)"
		} else {
			status += " done"
		}
		a.showMainStatus(status)
		return a, refreshCmd

	case common.StatusMsg:
		a.showStatus(msg.Text)
		if msg.AutoClear {
			return a, a.scheduleClearStatus()
		}
		return a, nil

	case common.StatusClearMsg:
		a.mainScreen.ClearStatus(msg.Seq)
		if a.manageModel != nil {
			a.manageModel.ClearStatus(msg.Seq)
		}
		return a, nil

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

	ctx, cancel := context.WithCancel(a.appCtx)
	a.cancelCtx = cancel
	cachedRepos := make(map[string]git.RepoInfo)
	for _, repo := range git.LoadDiscoveryCache(a.rootDir, a.recursive) {
		cachedRepos[repo.Path] = repo
		a.mainScreen.AddCachedRepo(repo)
	}

	opts := git.DiscoveryOptions{
		RootDir:     a.rootDir,
		Recursive:   a.recursive,
		Git:         a.git,
		Fetch:       !a.noFetch,
		Coordinator: a.coordinator,
		CachedRepos: cachedRepos,
	}

	ch := git.Discover(ctx, opts)
	return waitForDiscovery(ch, a.discoveryGeneration)
}

// syncManageWithRow passes what the row at path knows about the remote, its
// verification and confirmed default branch, on to the manage view showing it.
func (a *App) syncManageWithRow(path string) {
	if a.manageModel != nil && a.manageModel.Repo.Path == path {
		a.manageModel.UpdateRepo(a.manageModel.Repo.KeepConfirmedDefault(a.mainScreen.Repo(path)))
		a.manageModel.SetVerified(a.mainScreen.Verification(path).Actionable())
	}
}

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
func (a *App) countBulkTick(msg common.BulkOperationTickMsg) (summary string, complete bool) {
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
		return "", false
	}
	delete(a.bulkBatches, msg.Batch)
	return progress.summary(msg.Op), true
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
		updated, _ := g.GetRepoInfo(ctx, path)
		return common.RepoUpdatedMsg{Repo: updated, Verified: verified, RemoteError: remoteError, Source: common.RepoUpdateUserAction}
	}
}

func (a *App) scheduleAutoRefresh() tea.Cmd {
	return tea.Tick(autoRefreshInterval, func(time.Time) tea.Msg {
		return common.RefreshTickMsg{}
	})
}

// showMainStatus shows a transient message on the main screen only.
func (a *App) showMainStatus(text string) {
	a.statusSeq++
	a.mainScreen.SetStatus(text, a.statusSeq)
}

// showStatus shows a transient message on the main screen and, if it is open,
// the manage view.
func (a *App) showStatus(text string) {
	a.showMainStatus(text)
	if a.manageModel != nil {
		a.manageModel.SetStatus(text, a.statusSeq)
	}
}

// scheduleClearStatus clears the latest status message after statusClearDelay,
// unless another message has replaced it by then.
func (a *App) scheduleClearStatus() tea.Cmd {
	seq := a.statusSeq
	return tea.Tick(statusClearDelay, func(time.Time) tea.Msg {
		return common.StatusClearMsg{Seq: seq}
	})
}

// waitForDiscovery reads one result from the channel and returns it as a message.
func waitForDiscovery(ch <-chan git.DiscoveryResult, generations ...uint64) tea.Cmd {
	generation := uint64(0)
	if len(generations) > 0 {
		generation = generations[0]
	}
	return func() tea.Msg {
		result, ok := <-ch
		if !ok {
			return common.DiscoveryCompleteMsg{Complete: true, DiscoveryGeneration: generation}
		}
		if result.LocalDone {
			return common.DiscoveryCompleteMsg{LocalDone: true, DiscoveryGeneration: generation, Ch: ch}
		}
		return common.RepoDiscoveredMsg{Repo: result.Repo, FetchErr: result.FetchErr, Path: result.Path, Skipped: result.Skipped, Revision: result.Revision, DiscoveryGeneration: generation, Local: result.Local, Ch: ch}
	}
}
