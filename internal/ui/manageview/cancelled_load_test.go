package manageview

import (
	"context"
	"errors"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/yachiko/fossor/internal/git"
)

// closingGit closes the view during every load. Git is then killed and reports
// only that, or for GetRepoInfo a repository whose status is an error.
type closingGit struct {
	git.Git
	closeView context.CancelFunc
}

var errKilled = errors.New(": signal: killed")

func (g closingGit) killed() error {
	g.closeView()
	return errKilled
}

func (g closingGit) GetChanges(context.Context, string) ([]git.ChangeInfo, error) {
	return nil, g.killed()
}
func (g closingGit) GetStashes(context.Context, string) ([]git.StashInfo, error) {
	return nil, g.killed()
}
func (g closingGit) GetLog(context.Context, string, int) ([]git.CommitInfo, error) {
	return nil, g.killed()
}
func (g closingGit) GetBranches(context.Context, string, string) ([]git.BranchInfo, error) {
	return nil, g.killed()
}
func (g closingGit) GetRemote(context.Context, string) (string, error) { return "", g.killed() }
func (g closingGit) GetRepoInfo(_ context.Context, path string) (git.RepoInfo, error) {
	return git.RepoInfo{Path: path, Status: git.StatusError, Error: g.killed()}, nil
}

// The diffs are covered by TestClosingViewCancelsDiffs.
func TestCancelledLoadsAreNotErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		tab  int
		load func(*Model) tea.Cmd
	}{
		"changes":  {TabStatus, (*Model).loadChanges},
		"stashes":  {TabStash, (*Model).refreshStash},
		"commits":  {TabHistory, (*Model).loadCommits},
		"branches": {TabBranches, (*Model).loadBranches},
		"remote":   {TabStatus, (*Model).loadRemote},
		"refresh":  {TabStatus, (*Model).refreshRepo},
	} {
		for _, when := range []string{"before", "during"} {
			t.Run(name+"/"+when, func(t *testing.T) {
				m := newConfirmModel(tc.tab)
				m.changes = []git.ChangeInfo{trackedChange}
				ctx, closeView := context.WithCancel(context.Background())
				defer closeView()
				m.SetContext(ctx, 3)
				m.Git = closingGit{closeView: closeView}
				if when == "before" {
					m.Git = git.NewExecGit()
					m.Repo.Path = t.TempDir()
				}
				before := m.View()

				load := tc.load(&m)
				if when == "before" {
					closeView()
				}
				if _, cmd := m.HandleInternalMsg(load()); cmd != nil {
					t.Error("the cancelled load had an effect")
				}
				if after := m.View(); after != before {
					t.Errorf("the cancelled load is visible:\n%s", after)
				}
			})
		}
	}
}

func TestCancelledLockScanIsNotAnError(t *testing.T) {
	m, _ := newLockModel(t)
	ctx, closeView := context.WithCancel(context.Background())
	m.SetContext(ctx, 7)
	scan := m.Update(runeKey('L'))
	closeView()
	if _, cmd := m.HandleInternalMsg(scan()); cmd != nil || m.statusMsg != "" {
		t.Errorf("the cancelled scan reported %q", m.statusMsg)
	}
}
