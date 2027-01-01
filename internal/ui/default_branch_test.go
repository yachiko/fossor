package ui

import (
	"context"
	"io"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/yachiko/fossor/internal/git"
	"github.com/yachiko/fossor/internal/ui/common"
)

// staleHeadGit is a fake for a checkout on trunk whose local refs still name
// main as the default branch. It records the branches switched to.
type staleHeadGit struct {
	git.Git
	branch   string
	switched []string
}

func (g *staleHeadGit) GetRepoInfo(_ context.Context, path string) (git.RepoInfo, error) {
	info := git.RepoInfo{Path: path, Name: "repo", Branch: g.branch, DefaultBranch: "main", Ahead: 1, Status: git.StatusNonDefault}
	if g.branch == "main" {
		info.Status = git.StatusAhead
	}
	return info, nil
}

func (g *staleHeadGit) Fetch(context.Context, string) error          { return nil }
func (g *staleHeadGit) Pull(context.Context, string) (string, error) { return "", nil }

func (g *staleHeadGit) SwitchBranch(_ context.Context, _, branch string) (string, error) {
	g.switched = append(g.switched, branch)
	return "", nil
}

func (g *staleHeadGit) GetStashes(context.Context, string) ([]git.StashInfo, error) { return nil, nil }
func (g *staleHeadGit) GetChanges(context.Context, string) ([]git.ChangeInfo, error) {
	return nil, nil
}
func (g *staleHeadGit) GetRemote(context.Context, string) (string, error) { return "", nil }

var confirmedAt = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// confirmTrunk delivers the remote discovery result that confirms trunk.
func confirmTrunk(a *App, g *staleHeadGit, path string) {
	repo, _ := g.GetRepoInfo(context.Background(), path)
	repo.DefaultBranch, repo.DefaultBranchCheckedAt = "trunk", confirmedAt
	repo.Status = git.StatusNonDefault
	if repo.Branch == "trunk" {
		repo.Status = git.StatusAhead
	}
	a.Update(common.RepoDiscoveredMsg{Repo: repo, Path: path, DiscoveryGeneration: a.discoveryGeneration, Ch: closedDiscovery()})
}

func newStaleHeadApp(t *testing.T, g *staleHeadGit, path string) *App {
	t.Helper()
	useTempCache(t)
	instantStatusClear(t)
	a := NewApp(g, t.TempDir(), false, false, true, "")
	a.liveRepos = make(map[string]git.RepoInfo)
	a.localRepos = make(map[string]git.RepoInfo)
	a.discoveryGeneration = 1
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 20})
	repo, _ := g.GetRepoInfo(context.Background(), path)
	a.Update(common.RepoDiscoveredMsg{Repo: repo, Path: path, Local: true, DiscoveryGeneration: 1, Ch: closedDiscovery()})
	return a
}

func assertTrunk(t *testing.T, where string, repo git.RepoInfo, status git.RepoStatus) {
	t.Helper()
	if repo.DefaultBranch != "trunk" || !repo.DefaultBranchCheckedAt.Equal(confirmedAt) || repo.Status != status {
		t.Errorf("%s: default %q confirmed at %v, status %v; want trunk, %v, %v",
			where, repo.DefaultBranch, repo.DefaultBranchCheckedAt, repo.Status, confirmedAt, status)
	}
}

// deliver runs cmd and everything its messages lead to, and returns how many
// repo updates were among them.
func deliver(a *App, cmd tea.Cmd) int {
	updates := 0
	for _, msg := range collect(cmd) {
		if _, ok := msg.(common.RepoUpdatedMsg); ok {
			updates++
		}
		_, next := a.Update(msg)
		updates += deliver(a, next)
	}
	return updates
}

func pressKey(a *App, key string) tea.Cmd {
	_, cmd := a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)})
	return cmd
}

func TestRefreshKeepsConfirmedDefaultBranch(t *testing.T) {
	visitManageView := func(a *App) tea.Cmd {
		a.Update(common.SwitchToManageMsg{Repo: a.mainScreen.Repo("/repo")})
		_, cmd := a.Update(common.SwitchToMainMsg{})
		return cmd
	}
	for _, tc := range []struct {
		name    string
		branch  string
		refresh func(*App) tea.Cmd
	}{
		{"auto-refresh", "trunk", func(a *App) tea.Cmd { return a.mainScreen.RefreshSelected(a.git) }},
		{"pull", "trunk", func(a *App) tea.Cmd { return pressKey(a, "p") }},
		{"fetch", "trunk", func(a *App) tea.Cmd { return pressKey(a, "f") }},
		{"switch", "main", func(a *App) tea.Cmd { return pressKey(a, "d") }},
		{"bulk pull", "trunk", func(a *App) tea.Cmd { return pressKey(a, "P") }},
		{"bulk fetch", "trunk", func(a *App) tea.Cmd { return pressKey(a, "F") }},
		{"bulk switch", "main", func(a *App) tea.Cmd { return pressKey(a, "D") }},
		{"manage view visit", "trunk", visitManageView},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &staleHeadGit{branch: tc.branch}
			a := newStaleHeadApp(t, g, "/repo")
			confirmTrunk(a, g, "/repo")
			want := git.StatusAhead
			if tc.branch != "trunk" {
				want = git.StatusNonDefault
			}
			assertTrunk(t, "after discovery", a.mainScreen.Repo("/repo"), want)

			if got := deliver(a, tc.refresh(a)); got != 1 {
				t.Fatalf("refresh delivered %d repo updates, want 1", got)
			}
			assertTrunk(t, "after refresh", a.mainScreen.Repo("/repo"), want)

			// From another branch, switching to the default must target trunk.
			g.branch, g.switched = "topic", nil
			deliver(a, a.mainScreen.RefreshSelected(g))
			deliver(a, pressKey(a, "d"))
			if !slices.Equal(g.switched, []string{"trunk"}) {
				t.Errorf("switched to %v, want trunk", g.switched)
			}
		})
	}
}

// Auto-refresh does not supersede discovery, so its result can be read before
// the confirmation and delivered after it.
func TestConfirmationDuringRefreshIsKept(t *testing.T) {
	g := &staleHeadGit{branch: "trunk"}
	a := newStaleHeadApp(t, g, "/repo")
	pending := collect(a.mainScreen.RefreshSelected(g))
	confirmTrunk(a, g, "/repo")
	for _, msg := range pending {
		a.Update(msg)
	}
	assertTrunk(t, "main screen", a.mainScreen.Repo("/repo"), git.StatusAhead)
}

func TestUnconfirmedDefaultBranchFollowsLocalDetection(t *testing.T) {
	a := newStaleHeadApp(t, &staleHeadGit{branch: "trunk"}, "/repo")
	a.mainScreen.UpdateRepo(git.RepoInfo{Path: "/repo", Name: "repo", Branch: "trunk", DefaultBranch: "trunk"})
	deliver(a, pressKey(a, "f"))
	if got := a.mainScreen.Repo("/repo"); got.DefaultBranch != "main" || got.Status != git.StatusNonDefault {
		t.Errorf("row = %+v, want the locally detected default main", got)
	}
}

func TestNewerDiscoveryConfirmationWins(t *testing.T) {
	g := &staleHeadGit{branch: "trunk"}
	a := newStaleHeadApp(t, g, "/repo")
	confirmTrunk(a, g, "/repo")
	a.Update(common.SwitchToManageMsg{Repo: a.mainScreen.Repo("/repo")})

	repo := a.mainScreen.Repo("/repo")
	repo.DefaultBranch, repo.DefaultBranchCheckedAt, repo.Status = "develop", confirmedAt.Add(time.Hour), git.StatusNonDefault
	a.Update(common.RepoDiscoveredMsg{Repo: repo, Path: repo.Path, DiscoveryGeneration: 1, Ch: closedDiscovery()})
	if got := a.mainScreen.Repo("/repo"); got != repo {
		t.Errorf("row = %+v, want %+v", got, repo)
	}
	if got := a.manageModel.Repo; got != repo {
		t.Errorf("manage view = %+v, want %+v", got, repo)
	}
}

func TestManageViewAdoptsConfirmedDefaultBranch(t *testing.T) {
	t.Run("confirmed while open", func(t *testing.T) {
		g := &staleHeadGit{branch: "trunk"}
		a := newStaleHeadApp(t, g, "/repo")
		a.Update(common.SwitchToManageMsg{Repo: a.mainScreen.Repo("/repo")})
		confirmTrunk(a, g, "/repo")
		assertTrunk(t, "manage view", a.manageModel.Repo, git.StatusAhead)
	})
	t.Run("confirmed between key press and opening", func(t *testing.T) {
		g := &staleHeadGit{branch: "trunk"}
		a := newStaleHeadApp(t, g, "/repo")
		open := common.SwitchToManageMsg{Repo: a.mainScreen.Repo("/repo")}
		confirmTrunk(a, g, "/repo")
		a.Update(open)
		assertTrunk(t, "manage view", a.manageModel.Repo, git.StatusAhead)
	})
}

// manageProbe runs an App in a real program, checks the manage view after every
// message and quits once the view's own refresh has reached the main screen.
type manageProbe struct {
	*App
	t         *testing.T
	refreshed bool
}

func (p *manageProbe) Init() tea.Cmd { return nil }

func (p *manageProbe) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	_, cmd := p.App.Update(msg)
	if p.manageModel != nil {
		assertTrunk(p.t, "manage view", p.manageModel.Repo, git.StatusAhead)
	}
	if _, ok := msg.(common.RepoUpdatedMsg); ok {
		p.refreshed = true
		return p, tea.Quit
	}
	return p, cmd
}

// Manage view actions hand the terminal to git, which only a running program
// can do, so this test drives one.
func TestManageViewOwnRefreshKeepsConfirmedDefaultBranch(t *testing.T) {
	path := t.TempDir()
	if out, err := exec.Command("git", "init", path).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	g := &staleHeadGit{branch: "trunk"}
	a := newStaleHeadApp(t, g, path)
	confirmTrunk(a, g, path)
	a.Update(common.SwitchToManageMsg{Repo: a.mainScreen.Repo(path)})

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	probe := &manageProbe{App: a, t: t}
	p := tea.NewProgram(probe, tea.WithContext(ctx), tea.WithInput(strings.NewReader("")), tea.WithOutput(io.Discard), tea.WithoutSignalHandler())
	// "U" (submodule update) is a local action that is always enabled.
	go p.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("U")})
	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}
	if !probe.refreshed {
		t.Fatal("manage view did not refresh")
	}
	assertTrunk(t, "main screen", a.mainScreen.Repo(path), git.StatusAhead)
}
