package manageview

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/yachiko/fossor/internal/git"
	"github.com/yachiko/fossor/internal/ui/common"
)

// baseGit lists one branch, named after the default branch it is asked for, and
// records each request.
type baseGit struct {
	reloadGit
	asked *[]string
}

func (g baseGit) GetBranches(_ context.Context, _, defaultBranch string) ([]git.BranchInfo, error) {
	*g.asked = append(*g.asked, defaultBranch)
	return []git.BranchInfo{{Name: "vs-" + defaultBranch}}, nil
}

func baseModel(tab int) (m *Model, asked *[]string) {
	asked = new([]string)
	model := New(baseGit{asked: asked}, git.RepoInfo{Path: "/repo", DefaultBranch: "main"})
	m = &model
	m.SetSize(120, 30)
	m.activeTab = tab
	return m, asked
}

// deliver runs cmd and everything it leads to inside the view.
func deliver(m *Model, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			deliver(m, c)
		}
	case common.RepoUpdatedMsg:
		deliver(m, m.UpdateRepo(msg.Repo)) // as the application does
	default:
		_, next := m.HandleInternalMsg(msg)
		deliver(m, next)
	}
}

func TestDefaultBranchChangeReloadsBranchesOnce(t *testing.T) {
	changed := git.RepoInfo{Path: "/repo", DefaultBranch: "develop"}
	for name, update := range map[string]func(m *Model, repo git.RepoInfo) tea.Cmd{
		"from the application": (*Model).UpdateRepo,
		"from a refresh": func(m *Model, repo git.RepoInfo) tea.Cmd {
			m.repoRequest++
			_, cmd := m.HandleInternalMsg(repoRefreshedMsg{repo: repo, path: "/repo", request: m.repoRequest})
			return cmd
		},
	} {
		t.Run(name, func(t *testing.T) {
			m, asked := baseModel(TabStatus)
			deliver(m, m.switchTab(TabBranches))
			unchanged := m.Repo
			unchanged.Ahead, unchanged.Branch = 3, "other"
			deliver(m, update(m, unchanged))
			deliver(m, update(m, git.RepoInfo{Path: "/repo", Status: git.StatusError}))
			deliver(m, update(m, unchanged))
			if got := strings.Join(*asked, " "); got != "main" {
				t.Fatalf("loads without a change = %q", got)
			}

			deliver(m, update(m, changed))
			deliver(m, update(m, changed))
			if got := strings.Join(*asked, " "); got != "main develop" {
				t.Errorf("loads = %q, want one more", got)
			}
			if view := m.View(); !m.branchesLoaded || !strings.Contains(view, "vs-develop") {
				t.Errorf("not reloaded:\n%s", view)
			}
		})
	}
}

func TestBranchesComparedWithTheOldDefaultAreDropped(t *testing.T) {
	m, _ := baseModel(TabStatus)
	stale := m.switchTab(TabBranches)()
	reload := m.UpdateRepo(git.RepoInfo{Path: "/repo", DefaultBranch: "develop"})
	m.HandleInternalMsg(stale)
	if m.branchesLoaded || len(m.branches) != 0 {
		t.Fatalf("a stale result is shown: %+v", m.branches)
	}
	deliver(m, reload)
	m.HandleInternalMsg(stale)
	if len(m.branches) != 1 || m.branches[0].Name != "vs-develop" {
		t.Errorf("branches = %+v", m.branches)
	}
}

func TestDefaultBranchChangeBehindAnotherTabLoadsOnOpening(t *testing.T) {
	m, asked := baseModel(TabStatus)
	deliver(m, m.switchTab(TabBranches))
	m.switchTab(TabStatus)
	if m.UpdateRepo(git.RepoInfo{Path: "/repo", DefaultBranch: "develop"}) != nil {
		t.Error("loaded branches that are not shown")
	}
	deliver(m, m.switchTab(TabBranches))
	if got := strings.Join(*asked, " "); got != "main develop" {
		t.Errorf("loads = %q", got)
	}
}

// Both delete keys are always offered; what tells the user which one to use is
// the Merged column. Git itself refuses either while the worktree exists.
func TestMergedBranchOfAnotherWorktree(t *testing.T) {
	m, run := actionRepo(t)
	worktree := filepath.Join(t.TempDir(), "wt")
	run("worktree", "add", "-b", "done", worktree)
	selectBranch(t, m, "done")
	var row string
	for line := range strings.Lines(m.View()) {
		if strings.Contains(line, "> done") {
			row = line
		}
	}
	if !strings.Contains(row, "✓") {
		t.Errorf("not shown as merged: %q", row)
	}
	if view := press(t, m, "d"); !strings.Contains(view, "delete done: error: ") {
		t.Errorf("git's refusal is not shown:\n%s", view)
	}

	run("worktree", "remove", worktree)
	selectBranch(t, m, "done")
	assertShown(t, press(t, m, "d"), "delete done: Deleted branch done")

	run("worktree", "add", "-b", "open", worktree)
	run("-C", worktree, "commit", "--allow-empty", "-m", "open")
	selectBranch(t, m, "open")
	if view := m.View(); strings.Contains(view, "✓") {
		t.Errorf("an unmerged branch is shown as merged:\n%s", view)
	}
	m.Update(runeKey('D'))
	if m.mode != modeConfirm || m.confirm.target != "open" {
		t.Error("force delete does not ask")
	}
}
