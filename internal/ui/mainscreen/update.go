package mainscreen

import (
	"context"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/yachiko/fossor/internal/git"
	"github.com/yachiko/fossor/internal/ui/common"
)

func (m *Model) Update(msg tea.Msg) tea.Cmd {
	if m.searching {
		return m.updateSearch(msg)
	}

	switch msg := msg.(type) {
	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return nil
}

func (m *Model) handleKey(msg tea.KeyMsg) tea.Cmd {
	switch {
	case key.Matches(msg, common.MainKeys.Quit):
		return func() tea.Msg { return common.QuitMsg{} }

	case key.Matches(msg, common.MainKeys.Enter):
		if repo, ok := m.SelectedRepo(); ok {
			return func() tea.Msg { return common.SwitchToManageMsg{Repo: repo} }
		}

	case msg.String() == " ":
		m.toggleSelectedGroup()

	case key.Matches(msg, common.MainKeys.Pull):
		return m.pullSelected()

	case key.Matches(msg, common.MainKeys.PullAll):
		return m.pullAll()

	case key.Matches(msg, common.MainKeys.Fetch):
		return m.fetchSelected()

	case key.Matches(msg, common.MainKeys.FetchAll):
		return m.fetchAll()

	case key.Matches(msg, common.MainKeys.SwitchDefault):
		return m.switchDefaultSelected()

	case key.Matches(msg, common.MainKeys.SwitchDefaultAll):
		return m.switchDefaultAll()

	case key.Matches(msg, common.MainKeys.Open):
		return m.openSelected()

	case key.Matches(msg, common.MainKeys.Search):
		m.searching = true
		m.searchText.Focus()
		return m.searchText.Cursor.BlinkCmd()

	case key.Matches(msg, common.MainKeys.Filter):
		m.cycleFilter()
		m.refilter()
		m.clampCursor()

	case key.Matches(msg, common.MainKeys.Sort1):
		m.toggleSort(SortName)
	case key.Matches(msg, common.MainKeys.Sort2):
		m.toggleSort(SortBranch)
	case key.Matches(msg, common.MainKeys.Sort3):
		m.toggleSort(SortAhead)
	case key.Matches(msg, common.MainKeys.Sort4):
		m.toggleSort(SortBehind)
	case key.Matches(msg, common.MainKeys.Sort5):
		m.toggleSort(SortChanges)
	case key.Matches(msg, common.MainKeys.Sort6):
		m.toggleSort(SortStatus)

	case msg.String() == "up" || msg.String() == "k":
		m.cursor--
		m.clampCursor()

	case msg.String() == "down" || msg.String() == "j":
		m.cursor++
		m.clampCursor()

	case msg.String() == "pgup":
		m.cursor -= m.TableHeight()
		m.clampCursor()

	case msg.String() == "pgdown":
		m.cursor += m.TableHeight()
		m.clampCursor()

	case msg.String() == "G":
		rows := m.visibleRows()
		if len(rows) > 0 {
			m.cursor = len(rows) - 1
		}
		m.clampCursor()

	case msg.String() == "g":
		m.cursor = 0
		m.clampCursor()

	}

	return nil
}

func (m *Model) toggleSelectedGroup() bool {
	rows := m.visibleRows()
	if m.cursor >= len(rows) || rows[m.cursor].groupKey == "" || (rows[m.cursor].repoIndex >= 0 && !rows[m.cursor].groupRoot) {
		return false
	}
	key := rows[m.cursor].groupKey
	m.collapsed[key] = !m.collapsed[key]
	m.rows = nil
	m.clampCursor()
	return true
}

func (m *Model) updateSearch(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		switch msg.String() {
		case "esc":
			m.searching = false
			m.searchText.Blur()
			m.searchText.SetValue("")
			m.refilter()
			return nil
		case "enter":
			m.searching = false
			m.searchText.Blur()
			return nil
		}
	}
	var cmd tea.Cmd
	m.searchText, cmd = m.searchText.Update(msg)
	m.refilter()
	return cmd
}

func (m *Model) toggleSort(col SortColumn) {
	if m.sortCol == col {
		m.sortAsc = !m.sortAsc
	} else {
		m.sortCol = col
		m.sortAsc = true
	}
	m.refilter()
}

func (m *Model) openSelected() tea.Cmd {
	if m.OpenCmd == "" {
		return nil
	}
	repo, ok := m.SelectedRepo()
	if !ok {
		return nil
	}
	parts := strings.Fields(m.OpenCmd)
	if len(parts) == 0 {
		return nil
	}
	args := append(parts[1:], repo.Path)
	cmd := exec.Command(parts[0], args...)
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		return common.OperationResultMsg{RepoName: repo.Name, Op: "open", Err: err}
	})
}

func (m *Model) pullSelected() tea.Cmd {
	repo, ok := m.SelectedRepo()
	if !ok {
		return nil
	}
	g := m.Git
	var operationErr error
	var revision uint64
	return tea.Sequence(
		func() tea.Msg {
			return common.StatusMsg{Text: "Pulling " + repo.Name + "..."}
		},
		func() tea.Msg {
			ctx := m.operationContext()
			var output string
			var err error
			if m.Coordinator != nil {
				revision, _, err = m.Coordinator.Run(ctx, repo.CoordinatorKey(), true, func(ctx context.Context) error {
					output, err = g.Pull(ctx, repo.Path)
					return err
				})
			} else {
				output, err = g.Pull(ctx, repo.Path)
			}
			operationErr = err
			return common.OperationResultMsg{RepoName: repo.Name, Op: "pull", Output: output, Err: err}
		},
		func() tea.Msg {
			ctx := m.operationContext()
			readAt := time.Now()
			updated, _ := g.GetRepoInfo(ctx, repo.Path)
			return common.RepoUpdatedMsg{Repo: updated, Verified: operationErr == nil, RemoteError: operationErr != nil, Err: operationErr, Revision: revision, ReadAt: readAt, Source: common.RepoUpdateUserAction}
		},
	)
}

func (m *Model) fetchSelected() tea.Cmd {
	repo, ok := m.SelectedRepo()
	if !ok {
		return nil
	}
	g := m.Git
	var operationErr error
	var revision uint64
	return tea.Sequence(
		func() tea.Msg {
			return common.StatusMsg{Text: "Fetching " + repo.Name + "..."}
		},
		func() tea.Msg {
			ctx := m.operationContext()
			var err error
			if m.Coordinator != nil {
				revision, _, err = m.Coordinator.Run(ctx, repo.CoordinatorKey(), true, func(ctx context.Context) error { return g.Fetch(ctx, repo.Path) })
			} else {
				err = g.Fetch(ctx, repo.Path)
			}
			operationErr = err
			if err != nil {
				return common.OperationResultMsg{RepoName: repo.Name, Op: "fetch", Err: err}
			}
			return common.OperationResultMsg{RepoName: repo.Name, Op: "fetch"}
		},
		func() tea.Msg {
			ctx := m.operationContext()
			readAt := time.Now()
			updated, _ := g.GetRepoInfo(ctx, repo.Path)
			return common.RepoUpdatedMsg{Repo: updated, Verified: operationErr == nil, RemoteError: operationErr != nil, Err: operationErr, Revision: revision, ReadAt: readAt, Source: common.RepoUpdateUserAction}
		},
	)
}

func (m *Model) switchDefaultSelected() tea.Cmd {
	repo, ok := m.SelectedRepo()
	if !ok || !m.IsActionable(repo) {
		return nil
	}
	if repo.Branch == repo.DefaultBranch {
		return func() tea.Msg {
			return common.StatusMsg{Text: repo.Name + ": already on " + repo.DefaultBranch, AutoClear: true}
		}
	}
	g := m.Git
	return tea.Sequence(
		func() tea.Msg {
			return common.StatusMsg{Text: "Switching " + repo.Name + " to " + repo.DefaultBranch + "..."}
		},
		func() tea.Msg {
			ctx := m.operationContext()
			_, err := g.SwitchBranch(ctx, repo.Path, repo.DefaultBranch)
			return common.OperationResultMsg{RepoName: repo.Name, Op: "switch", Err: err}
		},
		func() tea.Msg {
			ctx := m.operationContext()
			readAt := time.Now()
			updated, _ := g.GetRepoInfo(ctx, repo.Path)
			return common.RepoUpdatedMsg{Repo: updated, ReadAt: readAt, Source: common.RepoUpdateUserAction}
		},
	)
}

// bulkOpConcurrency caps how many parallel git subprocesses we spawn for
// pull-all / fetch-all / switch-all. Bounds fd / process pressure on large
// scans and shrinks the race window where stale .git/*.lock files can
// otherwise be left behind.
const bulkOpConcurrency = 8

// bulkTargets returns the visible repos that a bulk operation can work on. If
// there are none, reason says why; op completes "no visible repos to ...".
// unread is the number of visible repos left out because they have not been read.
func (m *Model) bulkTargets(op string) (repos []git.RepoInfo, unread int, reason string) {
	for _, idx := range m.visibleIndices() {
		if r := m.Repos[idx]; m.IsActionable(r) {
			repos = append(repos, r)
		} else {
			unread++
		}
	}
	switch {
	case len(repos) > 0:
	case unread > 0:
		reason = "No visible repos to " + op + " yet: the scan has not read them"
	default:
		reason = "No visible repos to " + op
	}
	return repos, unread, reason
}

// nothingToDo reports why a bulk operation did not start.
func nothingToDo(reason string) tea.Cmd {
	return func() tea.Msg { return common.StatusMsg{Text: reason, AutoClear: true} }
}

func (m *Model) switchDefaultAll() tea.Cmd {
	g, ctx := m.Git, m.operationContext()
	repos, unread, reason := m.bulkTargets("switch")
	if reason != "" {
		return nothingToDo(reason)
	}
	repos = slices.DeleteFunc(repos, func(r git.RepoInfo) bool { return r.Branch == r.DefaultBranch })
	if len(repos) == 0 {
		if unread > 0 {
			return nothingToDo("All visible repos read so far already on default branch")
		}
		return nothingToDo("All visible repos already on default branch")
	}
	m.bulkBatch++
	batch, total := m.bulkBatch, len(repos)
	sem := make(chan struct{}, bulkOpConcurrency)
	var cmds []tea.Cmd
	for _, r := range repos {
		r := r
		cmds = append(cmds, func() tea.Msg {
			sem <- struct{}{}
			defer func() { <-sem }()
			_, err := g.SwitchBranch(ctx, r.Path, r.DefaultBranch)
			return common.BulkOperationTickMsg{Batch: batch, Total: total, RepoName: r.Name, Path: r.Path, Op: "switch", Err: err}
		})
	}
	return tea.Sequence(
		func() tea.Msg {
			return common.StatusMsg{Text: "Switching visible repos to default branch..."}
		},
		tea.Batch(cmds...),
	)
}

func (m *Model) pullAll() tea.Cmd {
	repos, _, reason := m.bulkTargets("pull")
	if reason != "" {
		return nothingToDo(reason)
	}
	m.bulkBatch++
	batch, total := m.bulkBatch, len(repos)
	g, ctx, coordinator := m.Git, m.operationContext(), m.Coordinator
	sem := make(chan struct{}, bulkOpConcurrency)
	var cmds []tea.Cmd
	for _, r := range repos {
		r := r
		cmds = append(cmds, func() tea.Msg {
			sem <- struct{}{}
			defer func() { <-sem }()
			var err error
			var revision uint64
			if coordinator != nil {
				revision, _, err = coordinator.Run(ctx, r.CoordinatorKey(), true, func(ctx context.Context) error {
					_, err := g.Pull(ctx, r.Path)
					return err
				})
			} else {
				_, err = g.Pull(ctx, r.Path)
			}
			return common.BulkOperationTickMsg{Batch: batch, Total: total, RepoName: r.Name, Path: r.Path, Op: "pull", Err: err, Revision: revision}
		})
	}
	return tea.Sequence(
		func() tea.Msg {
			return common.StatusMsg{Text: "Pulling visible repos..."}
		},
		tea.Batch(cmds...),
	)
}

func (m *Model) fetchAll() tea.Cmd {
	repos, _, reason := m.bulkTargets("fetch")
	if reason != "" {
		return nothingToDo(reason)
	}
	m.bulkBatch++
	batch, total := m.bulkBatch, len(repos)
	g, ctx, coordinator := m.Git, m.operationContext(), m.Coordinator
	sem := make(chan struct{}, bulkOpConcurrency)
	var cmds []tea.Cmd
	for _, r := range repos {
		r := r
		cmds = append(cmds, func() tea.Msg {
			sem <- struct{}{}
			defer func() { <-sem }()
			var err error
			var revision uint64
			if coordinator != nil {
				revision, _, err = coordinator.Run(ctx, r.CoordinatorKey(), true, func(ctx context.Context) error {
					return g.Fetch(ctx, r.Path)
				})
			} else {
				err = g.Fetch(ctx, r.Path)
			}
			return common.BulkOperationTickMsg{Batch: batch, Total: total, RepoName: r.Name, Path: r.Path, Op: "fetch", Err: err, Revision: revision}
		})
	}
	return tea.Sequence(
		func() tea.Msg {
			return common.StatusMsg{Text: "Fetching visible repos..."}
		},
		tea.Batch(cmds...),
	)
}

// RefreshRepoCmd refreshes a single repo's status in the background. When
// fetch is true, runs git fetch before reading status; otherwise only re-reads
// local state. Use fetch=false after local operations where the remote is
// unchanged.
func RefreshRepoCmd(g git.Git, path string, fetch bool, contexts ...context.Context) tea.Cmd {
	ctx := context.Background()
	if len(contexts) > 0 && contexts[0] != nil {
		ctx = contexts[0]
	}
	return func() tea.Msg {
		if fetch {
			_ = g.Fetch(ctx, path)
		}
		readAt := time.Now()
		info, err := g.GetRepoInfo(ctx, path)
		if err == nil {
			return common.RepoUpdatedMsg{Repo: info, ReadAt: readAt}
		}
		return nil
	}
}

// RefreshSelected fetches and refreshes the currently selected repo in the
// background. The result carries the outcome of the fetch, unless a user
// operation pre-empted it, and no message for the status bar.
func (m *Model) RefreshSelected(g git.Git) tea.Cmd {
	repo, ok := m.SelectedRepo()
	if !ok {
		return nil
	}
	return func() tea.Msg {
		ctx := m.operationContext()
		ran := true
		var revision uint64
		var fetchErr error
		if m.Coordinator != nil {
			revision, ran, fetchErr = m.Coordinator.Run(ctx, repo.CoordinatorKey(), false, func(ctx context.Context) error {
				return git.BackgroundFetch(ctx, g, repo.Path)
			})
		} else {
			fetchErr = git.BackgroundFetch(ctx, g, repo.Path)
		}
		readAt := time.Now()
		info, err := g.GetRepoInfo(ctx, repo.Path)
		if err != nil || ctx.Err() != nil {
			return nil
		}
		msg := common.RepoUpdatedMsg{Repo: info, ReadAt: readAt}
		if ran {
			msg.Verified, msg.RemoteError, msg.Err, msg.Revision = fetchErr == nil, fetchErr != nil, fetchErr, revision
		}
		return msg
	}
}
