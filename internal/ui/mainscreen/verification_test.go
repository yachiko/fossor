package mainscreen

import (
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/yachiko/fossor/internal/git"
	"github.com/yachiko/fossor/internal/ui/common"
	"github.com/yachiko/fossor/internal/ui/uitest"
)

func TestUnverifiedRowsExcludedFromCountsAndBulkEligibility(t *testing.T) {
	m := New(nil, "", "")
	cached := git.RepoInfo{Path: "/cached", Status: git.StatusBehind}
	live := git.RepoInfo{Path: "/live", Status: git.StatusAhead}
	m.AddCachedRepo(cached)
	m.UpdateRepo(live)
	if m.IsActionable(cached) {
		t.Error("cached repo is actionable")
	}
	if !m.IsActionable(live) {
		t.Error("live repo is not actionable")
	}
	m.cycleFilter()
	if m.filterMode != FilterAhead {
		t.Errorf("filter = %v, want Ahead; cached Behind must be excluded", m.filterMode)
	}
	m.filterMode = FilterBehind
	if m.matchesFilter(cached) {
		t.Error("unverified row matched status filter")
	}
}

func TestPruneRemovesStaleCachedRows(t *testing.T) {
	m := New(nil, "", "")
	m.AddCachedRepo(git.RepoInfo{Path: "/gone"})
	m.AddCachedRepo(git.RepoInfo{Path: "/live"})
	m.Prune(map[string]bool{"/live": true})
	if len(m.Repos) != 1 || m.Repos[0].Path != "/live" {
		t.Fatalf("repos = %#v", m.Repos)
	}
	if _, ok := m.verification["/gone"]; ok {
		t.Error("stale verification metadata retained")
	}
}

func TestBulkOperationsSayWhyThereIsNothingToDo(t *testing.T) {
	cached := func(m *Model) { m.AddCachedRepo(git.RepoInfo{Path: "/cached", Branch: "topic", DefaultBranch: "main"}) }
	onDefault := func(m *Model) { m.UpdateRepo(git.RepoInfo{Path: "/live", Branch: "main", DefaultBranch: "main"}) }
	for _, tc := range []struct {
		name    string
		prepare []func(*Model)
		want    map[string]string // by key; a missing key starts the operation
	}{
		{"nothing visible", nil, map[string]string{
			"P": "No visible repos to pull", "F": "No visible repos to fetch", "D": "No visible repos to switch",
		}},
		{"all hidden by the search", []func(*Model){onDefault, func(m *Model) { press(m, "s", "nothing"); m.searching = false }}, map[string]string{
			"P": "No visible repos to pull", "F": "No visible repos to fetch", "D": "No visible repos to switch",
		}},
		{"nothing read", []func(*Model){cached}, map[string]string{
			"P": "No visible repos to pull yet: the scan has not read them",
			"F": "No visible repos to fetch yet: the scan has not read them",
			"D": "No visible repos to switch yet: the scan has not read them",
		}},
		{"all on default", []func(*Model){onDefault}, map[string]string{"D": "All visible repos already on default branch"}},
		{"partly read, rest on default", []func(*Model){cached, onDefault}, map[string]string{
			"D": "All visible repos read so far already on default branch",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := New(nil, "", "")
			for _, prepare := range tc.prepare {
				prepare(&m)
			}
			for _, key := range []string{"P", "F", "D"} {
				cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)})
				if cmd == nil {
					t.Fatalf("%s: no command", key)
				}
				got, refused := cmd().(common.StatusMsg)
				want, ok := tc.want[key]
				if refused != ok || ok && got != (common.StatusMsg{Text: want, AutoClear: true}) {
					t.Errorf("%s: message = %#v, want %q", key, got, want)
				}
			}
		})
	}
}

func TestRemoteErrorsMatchOnlyTheErrorFilter(t *testing.T) {
	m := New(nil, "", "")
	repo := git.RepoInfo{Path: "/remote-error", Status: git.StatusBehind}
	m.UpdateRepo(repo)
	m.SetVerification(repo.Path, RemoteError)
	m.filterMode = FilterError
	if !m.matchesFilter(repo) {
		t.Error("remote error did not match the error filter")
	}
	m.filterMode = FilterBehind
	if m.matchesFilter(repo) {
		t.Error("remote error matched its retained local status filter")
	}
	m.filterMode = FilterAll
	if !m.matchesFilter(repo) {
		t.Error("remote error did not match the all filter")
	}
	m.cycleFilter()
	if m.filterMode != FilterError {
		t.Errorf("filter = %v, want Error", m.filterMode)
	}
	if !strings.Contains(m.statusCountsView(), "1 error") {
		t.Errorf("status counts = %q, want one error", m.statusCountsView())
	}
}

func TestCheckingRowsAreCountedFilterableAndActionable(t *testing.T) {
	m := New(nil, "", "")
	repo := git.RepoInfo{Path: "/checking", Status: git.StatusBehind, Behind: 2}
	m.UpdateRepo(repo)
	m.SetVerification(repo.Path, Checking)
	if !m.IsActionable(repo) {
		t.Error("checking repo is not actionable")
	}
	if !strings.Contains(m.statusCountsView(), "1 behind") {
		t.Errorf("status counts = %q, want one behind", m.statusCountsView())
	}
	m.cycleFilter()
	if m.filterMode != FilterBehind || !m.matchesFilter(repo) {
		t.Errorf("filter = %v, want Behind matching the checking row", m.filterMode)
	}
	if cmd := m.pullAll(); cmd == nil {
		t.Error("pull-all skipped the checking row")
	}
}

func TestSetVerificationRefiltersActiveFilter(t *testing.T) {
	m := New(nil, "", "")
	repo := git.RepoInfo{Path: "/repo", Status: git.StatusBehind}
	m.AddCachedRepo(repo)
	m.filterMode = FilterBehind
	m.refilter()
	if len(m.visibleIndices()) != 0 {
		t.Fatal("cached row matched the Behind filter")
	}
	m.SetVerification(repo.Path, Checking)
	if len(m.visibleIndices()) != 1 {
		t.Error("row did not appear under the active filter once checking")
	}
}

func TestCheckingRowShowsLiveStatusNotStale(t *testing.T) {
	m := New(nil, "", "")
	m.SetSize(120, 20)
	repo := git.RepoInfo{Path: "/repo", Name: "repo", Branch: "main", DefaultBranch: "main", Status: git.StatusBehind, Behind: 2}
	m.UpdateRepo(repo)
	m.SetVerification(repo.Path, Checking)
	view := m.View()
	if strings.Contains(view, "stale") || !strings.Contains(view, "Behind") {
		t.Errorf("checking row should show its live status, got:\n%s", view)
	}
}

func TestCheckingRowIsDimmedAsAWhole(t *testing.T) {
	profile := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() { lipgloss.SetColorProfile(profile) })

	m := New(nil, "", "")
	m.SetSize(120, 20)
	for _, repo := range []git.RepoInfo{
		{Path: "/a", Name: "alpha", Branch: "main", DefaultBranch: "main", Status: git.StatusBehind, Behind: 1},
		{Path: "/b", Name: "beta", Branch: "main", DefaultBranch: "main", Status: git.StatusBehind, Behind: 2},
	} {
		m.UpdateRepo(repo)
		m.SetVerification(repo.Path, Checking)
	}
	// alpha is selected, beta is not; both must render every cell faint.
	for _, name := range []string{"alpha", "beta"} {
		var line string
		for _, l := range strings.Split(m.View(), "\n") {
			if strings.Contains(l, name) {
				line = l
			}
		}
		for _, cell := range []string{name, "Behind"} {
			if !uitest.FaintAt(line, cell) {
				t.Errorf("%s row: %q is not faint in %q", name, cell, line)
			}
		}
	}
}

func TestPermissionsByVerificationState(t *testing.T) {
	for state, want := range map[VerificationState]bool{
		Unverified: false, Verified: true, RemoteError: true, Checking: true,
	} {
		m := New(nil, "", "")
		repo := git.RepoInfo{Path: "/repo", Name: "repo", Branch: "topic", DefaultBranch: "main"}
		m.UpdateRepo(repo)
		m.SetVerification(repo.Path, state)
		if got := m.IsActionable(repo); got != want {
			t.Errorf("state %v: actionable = %v, want %v", state, got, want)
		}
		if got := m.switchDefaultSelected() != nil; got != want {
			t.Errorf("state %v: d allowed = %v, want %v", state, got, want)
		}
		for key, cmd := range map[string]tea.Cmd{"D": m.switchDefaultAll(), "P": m.pullAll(), "F": m.fetchAll()} {
			// Without an eligible row, the command only reports that.
			_, refused := cmd().(common.StatusMsg)
			if refused == want {
				t.Errorf("state %v: %s allowed = %v, want %v", state, key, !refused, want)
			}
		}
	}
}

func TestRemoteErrorRowRendering(t *testing.T) {
	profile := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() { lipgloss.SetColorProfile(profile) })

	m := New(nil, "", "")
	m.SetSize(100, 20)
	for _, name := range []string{"alpha", "beta"} {
		repo := git.RepoInfo{Path: "/" + name, Name: name, Branch: "topic", DefaultBranch: "main", Status: git.StatusNonDefault, Ahead: 1, Behind: 2, Changes: 3}
		m.UpdateRepo(repo)
		m.SetRemoteError(repo.Path, "offline")
	}
	var rows []string
	for _, line := range strings.Split(m.View(), "\n") {
		if strings.Contains(line, "remote error") {
			rows = append(rows, line)
		}
	}
	want := []string{
		"\x1b[38;5;203;48;5;59m  alpha                                topic                      1       2         3 remote error  \x1b[0m",
		"  beta                                 topic                      1       2         3 \x1b[38;5;203mremote error\x1b[0m  ",
	}
	if !slices.Equal(rows, want) {
		t.Errorf("rows = %q, want %q", rows, want)
	}
	if !strings.Contains(m.View(), "alpha: offline") {
		t.Error("reason of the selected row is not shown")
	}
}
