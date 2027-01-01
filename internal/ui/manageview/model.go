package manageview

import (
	"context"
	"fmt"
	"os/exec"
	"strings"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/yachiko/fossor/internal/git"
	"github.com/yachiko/fossor/internal/ui/common"
)

const (
	TabStatus   = 0
	TabHistory  = 1
	TabStash    = 2
	TabBranches = 3
	NumTabs     = 4
)

var tabNames = [NumTabs]string{"Status", "History", "Stash", "Branches"}

type mode int

const (
	modeNormal mode = iota
	modeConfirm
	modeInput
	modeCommit // inline commit message editor
)

// Model is the manage screen model.
type Model struct {
	Repo                    git.RepoInfo
	Git                     git.Git
	Coordinator             *git.OperationCoordinator
	remote                  string
	verified                bool
	verifyAfterRefresh      bool
	remoteErrorAfterRefresh bool
	ctx                     context.Context // ends when the view closes
	actionCtx               context.Context // ends when the application quits
	sessionID               uint64

	changesRequest, diffRequest, commitsRequest, remoteRequest   uint64
	repoRequest, stashRequest, stashDiffRequest, branchesRequest uint64
	stagedDiffRequest, locksRequest                              uint64

	// Cancel the latest load of each kind; nil before the first one.
	cancelDiff, cancelStashDiff, cancelStagedDiff context.CancelFunc

	activeTab int

	// Action system
	actions    []Action
	keyMap     map[string]int
	mode       mode
	pendingIdx int          // action awaiting text in modeInput
	confirm    confirmation // open prompt in modeConfirm
	textInput  textinput.Model

	// Status tab: file panels
	changes    []git.ChangeInfo
	fileCursor int
	fileScroll int
	diffView   viewport.Model
	diffLoaded bool
	changesErr error
	diffErr    error

	running string // action in progress, "" for none

	// Last finished action
	lastAction string
	lastOutput string
	lastErr    error
	resultTab  int    // tab that shows it besides Status
	failedLoad string // load whose error is shown instead, see reportLoadError
	stashErr   error

	// Commit mode
	commitInput    textarea.Model
	commitDiffView viewport.Model

	// History tab
	commits       []git.CommitInfo
	commitsLoaded bool
	commitsView   viewport.Model
	commitsErr    error

	// Stash tab
	stashEntries    []git.StashInfo
	stashCursor     int
	stashScroll     int
	stashDiffView   viewport.Model
	stashDiffLoaded bool
	stashDiffErr    error

	// Branches tab
	branches          []git.BranchInfo
	branchesLoaded    bool
	branchesBase      string // default branch the latest load compares with
	branchCursor      int
	branchScroll      int
	branchInputMode   bool   // true when entering new branch name or rename
	branchInputAction string // "create" or "rename"
	branchInputTarget string // branch to rename, whatever is selected by then
	branchInputNote   string // why enter did nothing, until the next key
	branchInput       textinput.Model
	branchesErr       error

	width  int
	height int

	// Status line, see status.go
	statusMsg      string
	statusIsOwn    bool // statusMsg comes from the view, not from the application
	statusSeq      uint64
	statusTimerDue bool
	notice         string
}

// Internal messages

type execFinishedMsg struct {
	action  string
	summary string
	err     error
	session uint64
	path    string // repository of a captured action, which may outlive its view
}

type remoteOperationReadyMsg struct {
	action  string
	cmd     *exec.Cmd
	release func()
	session uint64
}

type stashInfoMsg struct {
	stashes []git.StashInfo
	err     error
	session uint64
	path    string
	request uint64
}

type repoRefreshedMsg struct {
	repo        git.RepoInfo
	verified    bool
	remoteError bool
	err         error
	session     uint64
	path        string
	request     uint64
}

type changesLoadedMsg struct {
	changes []git.ChangeInfo
	err     error
	session uint64
	path    string
	request uint64
}

type diffLoadedMsg struct {
	path    string
	content viewport.Model // see diffContent
	err     error
	session uint64
	request uint64
}

type commitsLoadedMsg struct {
	commits []git.CommitInfo
	err     error
	session uint64
	path    string
	request uint64
}

type remoteLoadedMsg struct {
	remote  string
	err     error
	session uint64
	path    string
	request uint64
}

type stashDiffLoadedMsg struct {
	content viewport.Model // see diffContent
	err     error
	commit  string
	session uint64
	path    string
	request uint64
}

type stagedDiffLoadedMsg struct {
	content viewport.Model // see diffContent
	err     error
	session uint64
	path    string
	request uint64
}

type branchesLoadedMsg struct {
	branches []git.BranchInfo
	err      error
	session  uint64
	path     string
	request  uint64
}

// New creates a new manage screen model.
func New(g git.Git, repo git.RepoInfo, verified ...bool) Model {
	isVerified := true
	if len(verified) > 0 {
		isVerified = verified[0]
	}
	return newModel(g, repo, isVerified, nil)
}

// NewWithCoordinator creates a manage view whose remote actions share the
// main screen's worktree-family coordinator.
func NewWithCoordinator(g git.Git, repo git.RepoInfo, verified bool, coordinator *git.OperationCoordinator, sessionID uint64) Model {
	m := newModel(g, repo, verified, coordinator)
	m.sessionID = sessionID
	return m
}

func newModel(g git.Git, repo git.RepoInfo, isVerified bool, coordinator *git.OperationCoordinator) Model {
	actions := AllActions()
	km := make(map[string]int, len(actions))
	for i, a := range actions {
		km[a.Key] = i
	}

	ti := textinput.New()
	ti.CharLimit = 120

	ci := textarea.New()
	ci.Placeholder = "Commit message..."
	ci.CharLimit = 0
	ci.SetHeight(5)

	bi := textinput.New()
	bi.Placeholder = "Branch name..."
	bi.CharLimit = 100

	return Model{
		Repo:           repo,
		Git:            g,
		Coordinator:    coordinator,
		verified:       isVerified,
		ctx:            context.Background(),
		actionCtx:      context.Background(),
		actions:        actions,
		keyMap:         km,
		textInput:      ti,
		commitInput:    ci,
		branchInput:    bi,
		diffView:       viewport.New(80, 10),
		commitsView:    viewport.New(80, 20),
		stashDiffView:  viewport.New(80, 10),
		commitDiffView: viewport.New(80, 10),
	}
}

func (m *Model) Init() tea.Cmd {
	return tea.Batch(m.refreshStash(), m.loadChanges(), m.loadRemote())
}

func (m *Model) SetSize(w, h int) {
	m.width = w
	m.height = h
}

// UpdateRepo replaces the shown state of the repository. The returned command,
// which may be nil, reloads what was derived from the previous state.
func (m *Model) UpdateRepo(repo git.RepoInfo) tea.Cmd {
	m.Repo = repo
	// A repository whose state could not be read has no default branch.
	if repo.DefaultBranch == "" || repo.DefaultBranch == m.branchesBase {
		return nil
	}
	m.branchesRequest++ // drop a load that still compares with the old one
	m.branchesLoaded = false
	if m.activeTab != TabBranches {
		return nil // loaded when the tab is opened
	}
	return m.loadBranches()
}

// SetVerified updates remote verification supplied by the application shell.
func (m *Model) SetVerified(verified bool) { m.verified = verified }

// SetContext binds background loaders to the active manage-view session.
func (m *Model) SetContext(ctx context.Context, sessionID uint64) {
	m.ctx = ctx
	m.sessionID = sessionID
}

// SetActionContext binds local actions to the application: unlike the loaders,
// they are not stopped when the view closes.
func (m *Model) SetActionContext(ctx context.Context) { m.actionCtx = ctx }

// Data loaders

func (m *Model) loadChanges() tea.Cmd {
	ctx, g := m.ctx, m.Git
	path := m.Repo.Path
	m.changesRequest++
	request, session := m.changesRequest, m.sessionID
	return func() tea.Msg {
		changes, err := g.GetChanges(ctx, path)
		return changesLoadedMsg{changes: changes, err: loadError(ctx, err), session: session, path: path, request: request}
	}
}

// supersede cancels the previous load of a kind and returns the context for the
// next one. The load must call the returned function when it ends.
func (m *Model) supersede(previous *context.CancelFunc) (context.Context, context.CancelFunc) {
	if *previous != nil {
		(*previous)()
	}
	ctx, cancel := context.WithCancel(m.ctx)
	*previous = cancel
	return ctx, cancel
}

// loadError is the error of a load that ran with ctx. A git process killed by the
// end of ctx reports only its signal, so say what happened instead.
func loadError(ctx context.Context, err error) error {
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// loadedDiff renders the result of a diff load unless the load failed or was
// cancelled in the meantime.
func loadedDiff(ctx context.Context, diff git.Diff, err error) (viewport.Model, error) {
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return viewport.Model{}, err
	}
	return diffContent(diff), nil
}

func (m *Model) loadDiff(change git.ChangeInfo) tea.Cmd {
	g, repoPath := m.Git, m.Repo.Path
	ctx, cancel := m.supersede(&m.cancelDiff)
	m.diffRequest++
	request, session := m.diffRequest, m.sessionID
	return func() tea.Msg {
		defer cancel()
		diff, err := g.GetFileDiff(ctx, repoPath, change)
		content, err := loadedDiff(ctx, diff, err)
		return diffLoadedMsg{path: change.DestinationPath, content: content, err: err, session: session, request: request}
	}
}

func (m *Model) loadRemote() tea.Cmd {
	ctx, g := m.ctx, m.Git
	path := m.Repo.Path
	m.remoteRequest++
	request, session := m.remoteRequest, m.sessionID
	return func() tea.Msg {
		remote, err := g.GetRemote(ctx, path)
		return remoteLoadedMsg{remote: remote, err: loadError(ctx, err), session: session, path: path, request: request}
	}
}

func (m *Model) loadCommits() tea.Cmd {
	ctx, g := m.ctx, m.Git
	path := m.Repo.Path
	m.commitsRequest++
	request, session := m.commitsRequest, m.sessionID
	return func() tea.Msg {
		commits, err := g.GetLog(ctx, path, 50)
		return commitsLoadedMsg{commits: commits, err: loadError(ctx, err), session: session, path: path, request: request}
	}
}

func (m *Model) loadStashDiff(index int) tea.Cmd {
	repoPath := m.Repo.Path
	if index < 0 || index >= len(m.stashEntries) {
		return nil
	}
	g, entry := m.Git, m.stashEntries[index]
	ctx, cancel := m.supersede(&m.cancelStashDiff)
	m.stashDiffRequest++
	request, session := m.stashDiffRequest, m.sessionID
	return func() tea.Msg {
		defer cancel()
		diff, err := g.GetStashDiff(ctx, repoPath, entry.Commit)
		content, err := loadedDiff(ctx, diff, err)
		return stashDiffLoadedMsg{content: content, err: err, commit: entry.Commit, session: session, path: repoPath, request: request}
	}
}

func (m *Model) loadBranches() tea.Cmd {
	ctx, g := m.ctx, m.Git
	repoPath, defaultBranch := m.Repo.Path, m.Repo.DefaultBranch
	m.branchesBase = defaultBranch
	m.branchesRequest++
	request, session := m.branchesRequest, m.sessionID
	return func() tea.Msg {
		branches, err := g.GetBranches(ctx, repoPath, defaultBranch)
		return branchesLoadedMsg{branches: branches, err: loadError(ctx, err), session: session, path: repoPath, request: request}
	}
}

func (m *Model) loadStagedDiff() tea.Cmd {
	g, repoPath := m.Git, m.Repo.Path
	ctx, cancel := m.supersede(&m.cancelStagedDiff)
	m.stagedDiffRequest++
	request, session := m.stagedDiffRequest, m.sessionID
	return func() tea.Msg {
		defer cancel()
		diff, err := g.GetStagedDiff(ctx, repoPath)
		content, err := loadedDiff(ctx, diff, err)
		return stagedDiffLoadedMsg{content: content, err: err, session: session, path: repoPath, request: request}
	}
}

func (m *Model) refreshStash() tea.Cmd {
	ctx, g := m.ctx, m.Git
	path := m.Repo.Path
	m.stashRequest++
	request, session := m.stashRequest, m.sessionID
	return func() tea.Msg {
		stashes, err := g.GetStashes(ctx, path)
		return stashInfoMsg{stashes: stashes, err: loadError(ctx, err), session: session, path: path, request: request}
	}
}

func (m *Model) refreshRepo() tea.Cmd {
	ctx, g := m.ctx, m.Git
	path := m.Repo.Path
	verified := m.verifyAfterRefresh
	remoteError := m.remoteErrorAfterRefresh
	m.repoRequest++
	request, session := m.repoRequest, m.sessionID
	m.verifyAfterRefresh = false
	m.remoteErrorAfterRefresh = false
	return func() tea.Msg {
		updated, err := g.GetRepoInfo(ctx, path)
		if err == nil {
			err = ctx.Err() // a failed status is part of the info, not an error
		}
		return repoRefreshedMsg{repo: updated, err: loadError(ctx, err), verified: verified, remoteError: remoteError, session: session, path: path, request: request}
	}
}

func (m *Model) selectedFilePath() string {
	if len(m.changes) == 0 || m.fileCursor >= len(m.changes) {
		return ""
	}
	return m.changes[m.fileCursor].DestinationPath
}

func (m *Model) selectedChange() (git.ChangeInfo, bool) {
	if len(m.changes) == 0 || m.fileCursor >= len(m.changes) {
		return git.ChangeInfo{}, false
	}
	return m.changes[m.fileCursor], true
}

// renderCommits formats commit log for the History tab viewport.
func renderCommits(commits []git.CommitInfo) string {
	if len(commits) == 0 {
		return "  No commits found."
	}

	hashStyle := lipgloss.NewStyle().Foreground(common.ColorAccent)
	authorStyle := lipgloss.NewStyle().Foreground(common.ColorMuted)

	var b strings.Builder
	for _, c := range commits {
		fmt.Fprintf(&b, "  %s %s\n", hashStyle.Render(git.Sanitize(c.Short)), git.Sanitize(c.Subject))
		fmt.Fprintf(&b, "  %s  %s\n\n", authorStyle.Render(git.Sanitize(c.Author)), authorStyle.Render(c.Date.Format("2006-01-02 15:04")))
	}
	return b.String()
}
