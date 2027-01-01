package ui

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/yachiko/fossor/internal/git"
	"github.com/yachiko/fossor/internal/ui/common"
	"github.com/yachiko/fossor/internal/ui/uitest"
)

// TestDiscoveryRendersPendingRowsFaint drives the app through the discovery
// messages a real scan produces and inspects the rendered frame at each stage,
// so wiring regressions between discovery and the table show up, not only
// table rendering in isolation.
func TestDiscoveryRendersPendingRowsFaint(t *testing.T) {
	profile := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(profile) })
	cacheDir := git.CacheDir
	git.CacheDir = t.TempDir()
	t.Cleanup(func() { git.CacheDir = cacheDir })

	a := NewApp(nil, t.TempDir(), false, false, true, "")
	a.liveRepos = make(map[string]git.RepoInfo)
	a.localRepos = make(map[string]git.RepoInfo)
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 20})
	repo := func(name string) git.RepoInfo {
		return git.RepoInfo{Path: "/" + name, Name: name, Branch: "main", DefaultBranch: "main", Behind: 1, Status: git.StatusBehind}
	}

	// Cached rows are not read yet: muted and labelled stale, not faint.
	for _, name := range []string{"alpha", "beta"} {
		a.mainScreen.AddCachedRepo(repo(name))
	}
	for _, name := range []string{"alpha", "beta"} {
		line := renderedRow(t, a, name)
		if uitest.FaintAt(line, name) || !strings.Contains(line, "stale") {
			t.Errorf("cached %s row = %q, want muted stale row without faint", name, line)
		}
	}

	// Local results arrive while fetches are pending: the whole row is faint,
	// including the live status. alpha is selected, beta is not.
	for _, name := range []string{"alpha", "beta"} {
		r := repo(name)
		a.Update(common.RepoDiscoveredMsg{Repo: r, Path: r.Path, Local: true})
	}
	for _, name := range []string{"alpha", "beta"} {
		line := renderedRow(t, a, name)
		if strings.Contains(line, "stale") || !uitest.FaintAt(line, name) || !uitest.FaintAt(line, "Behind") {
			t.Errorf("pending %s row = %q, want live status rendered faint", name, line)
		}
	}

	// A completed refresh restores normal rendering for that row only.
	alpha := repo("alpha")
	a.Update(common.RepoDiscoveredMsg{Repo: alpha, Path: alpha.Path})
	if line := renderedRow(t, a, "alpha"); uitest.FaintAt(line, "alpha") || uitest.FaintAt(line, "Behind") {
		t.Errorf("refreshed alpha row = %q, want no faint", line)
	}
	if line := renderedRow(t, a, "beta"); !uitest.FaintAt(line, "beta") {
		t.Errorf("still pending beta row = %q, want faint", line)
	}
}

func renderedRow(t *testing.T, a *App, name string) string {
	t.Helper()
	for _, line := range strings.Split(a.View(), "\n") {
		if strings.Contains(line, name) {
			return line
		}
	}
	t.Fatalf("no rendered row contains %q:\n%s", name, a.View())
	return ""
}

// newScanningApp returns a sized app with colours forced on and one local
// discovery result received, so the status bar shows scan progress.
func newScanningApp(t *testing.T) *App {
	t.Helper()
	profile := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(profile) })
	cacheDir := git.CacheDir
	git.CacheDir = t.TempDir()
	t.Cleanup(func() { git.CacheDir = cacheDir })

	a := NewApp(nil, t.TempDir(), false, false, true, "")
	a.liveRepos = make(map[string]git.RepoInfo)
	a.localRepos = make(map[string]git.RepoInfo)
	a.discovering = true
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 20})
	repo := git.RepoInfo{Path: "/alpha", Name: "alpha", Branch: "main", DefaultBranch: "main"}
	a.Update(common.RepoDiscoveredMsg{Repo: repo, Path: repo.Path, Local: true})
	return a
}

func assertNoSpinner(t *testing.T, a *App) {
	t.Helper()
	view := a.View()
	for _, frame := range a.spinner.Spinner.Frames {
		if strings.Contains(view, strings.TrimSpace(frame)) {
			t.Errorf("view contains spinner frame %q:\n%s", frame, view)
		}
	}
}

func TestStatusBarKeepsSpinnerEscapes(t *testing.T) {
	a := newScanningApp(t)
	frame := a.spinner.View()
	if !strings.Contains(frame, "\x1b[") {
		t.Fatalf("spinner frame %q has no colour; the test proves nothing", frame)
	}

	line := renderedRow(t, a, "Scanning... (1 repos found; refreshing 0/1)")
	if !strings.Contains(line, frame) || strings.Contains(line, "?[") {
		t.Errorf("scan status line = %q, want intact spinner %q", line, frame)
	}

	a.Update(common.DiscoveryCompleteMsg{LocalDone: true})
	line = renderedRow(t, a, "Refreshing remotes: 0/1")
	if !strings.Contains(line, frame) || strings.Contains(line, "?[") {
		t.Errorf("refresh status line = %q, want intact spinner %q", line, frame)
	}
}

func TestSpinnerTickAnimatesStatusBar(t *testing.T) {
	a := newScanningApp(t)
	before := a.spinner.View()
	_, cmd := a.Update(a.spinner.Tick())
	if cmd == nil {
		t.Error("spinner tick during discovery did not schedule the next tick")
	}
	after := a.spinner.View()
	if before == after {
		t.Fatalf("spinner did not advance from %q", before)
	}
	if line := renderedRow(t, a, "Scanning..."); !strings.Contains(line, after) || strings.Contains(line, before) {
		t.Errorf("status line after tick = %q, want frame %q instead of %q", line, after, before)
	}
}

func TestStatusBarSanitisesMessages(t *testing.T) {
	a := newScanningApp(t)
	a.Update(common.StatusMsg{Text: "Pulling evil\x1b[2Jrepo"})
	if line := renderedRow(t, a, "Pulling"); !strings.Contains(line, "evil?[2Jrepo") {
		t.Errorf("status line = %q, want ESC neutralised", line)
	}
	// Operation messages carry no spinner, even while discovery is running.
	assertNoSpinner(t, a)
	a.Update(a.spinner.Tick())
	assertNoSpinner(t, a)
}

func TestNoSpinnerAfterDiscovery(t *testing.T) {
	a := newScanningApp(t)
	tick := a.spinner.Tick()
	a.Update(common.DiscoveryCompleteMsg{LocalDone: true})
	a.Update(common.DiscoveryCompleteMsg{Complete: true})
	renderedRow(t, a, "Scan complete: 1 repos")
	assertNoSpinner(t, a)

	// A tick already in flight must not bring the spinner back.
	a.Update(tick)
	assertNoSpinner(t, a)
}

func TestLongOperationErrorKeepsFrameHeight(t *testing.T) {
	const height = 20
	a := newScanningApp(t)
	a.Update(tea.WindowSizeMsg{Width: 120, Height: height})
	a.Update(common.StatusMsg{Text: "ok"})
	want := lipgloss.Height(a.View())
	if want > height {
		t.Fatalf("frame with a short status is %d lines, terminal has %d", want, height)
	}

	stderr := "error: " + strings.Repeat("cannot pull with rebase ", 20) + "\nhint: commit or stash them.\n: exit status 1"
	a.Update(common.OperationResultMsg{RepoName: "alpha", Op: "pull", Err: errors.New(stderr)})
	for _, width := range []int{80, 120, 200} {
		a.Update(tea.WindowSizeMsg{Width: width, Height: height})
		if got := lipgloss.Height(a.View()); got != want {
			t.Errorf("width %d: frame is %d lines, want %d as with a short status", width, got, want)
		}
		line := renderedRow(t, a, "pull alpha: error:")
		if strings.Contains(line, "?") || !strings.Contains(line, "…") {
			t.Errorf("width %d: status line = %q, want truncated first line", width, line)
		}
	}
}

func TestFirstFrameShowsScan(t *testing.T) {
	for _, cached := range []bool{false, true} {
		t.Run(fmt.Sprintf("cached=%v", cached), func(t *testing.T) {
			useTempCache(t)
			root := t.TempDir()
			if cached {
				repo := git.RepoInfo{Path: filepath.Join(root, "alpha"), Name: "alpha", Branch: "main", DefaultBranch: "main", Status: git.StatusUpToDate}
				git.SaveDiscoveryCache(root, false, git.NextDiscoveryCacheSeq(), []git.RepoInfo{repo})
			}
			a := NewApp(git.NewExecGit(), root, false, true, true, "")
			t.Cleanup(func() { a.cancelApp() })
			a.Init() // the commands it returns, which deliver results, are not run
			a.Update(tea.WindowSizeMsg{Width: 120, Height: 20})
			assertProgress(t, a, "Scanning... (0 repos found")
			if got := strings.Contains(a.View(), "stale"); got != cached {
				t.Errorf("cached row shown = %v, want %v:\n%s", got, cached, a.View())
			}
		})
	}
}
