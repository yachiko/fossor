package manageview

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/yachiko/fossor/internal/git"
)

// fakeDiffGit answers the diff methods only; any other call panics.
type fakeDiffGit struct {
	git.Git
	diff git.Diff
	err  error

	ctx    context.Context
	path   string
	change git.ChangeInfo
}

func (g *fakeDiffGit) GetFileDiff(ctx context.Context, path string, change git.ChangeInfo) (git.Diff, error) {
	g.change = change
	return g.read(ctx, path)
}

func (g *fakeDiffGit) GetStagedDiff(ctx context.Context, path string) (git.Diff, error) {
	return g.read(ctx, path)
}

func (g *fakeDiffGit) GetStashDiff(ctx context.Context, path, _ string) (git.Diff, error) {
	return g.read(ctx, path)
}

func (g *fakeDiffGit) read(ctx context.Context, path string) (git.Diff, error) {
	g.ctx, g.path = ctx, path
	if err := ctx.Err(); err != nil {
		return git.Diff{}, fmt.Errorf("git diff: %w", err)
	}
	return g.diff, g.err
}

type sessionKey struct{}

func newDiffModel(g git.Git) Model {
	m := New(g, git.RepoInfo{Path: "/repo"}, true)
	m.SetContext(context.WithValue(context.Background(), sessionKey{}, "manage"), 4)
	m.SetSize(160, 40)
	m.changes = []git.ChangeInfo{
		{Staged: 'M', DestinationPath: "first.go"},
		{Staged: 'R', Unstaged: 'M', SourcePath: "old.go", DestinationPath: "new.go"},
	}
	m.stashEntries = []git.StashInfo{{Ref: "stash@{0}"}, {Ref: "stash@{1}"}}
	return m
}

// diffKinds lists every kind of diff the manage view loads, with the panel
// that shows it.
var diffKinds = []struct {
	name    string
	open    func(*Model) // selects where the diff is visible
	load    func(*Model) tea.Cmd
	content func(tea.Msg) viewport.Model
	panel   func(*Model) *viewport.Model
}{
	{
		name:    "file",
		open:    func(*Model) {},
		load:    func(m *Model) tea.Cmd { return m.loadDiff(m.changes[0]) },
		content: func(msg tea.Msg) viewport.Model { return msg.(diffLoadedMsg).content },
		panel:   func(m *Model) *viewport.Model { return &m.diffView },
	},
	{
		name:    "staged",
		open:    func(m *Model) { m.mode = modeCommit },
		load:    (*Model).loadStagedDiff,
		content: func(msg tea.Msg) viewport.Model { return msg.(stagedDiffLoadedMsg).content },
		panel:   func(m *Model) *viewport.Model { return &m.commitDiffView },
	},
	{
		name:    "stash",
		open:    func(m *Model) { m.activeTab = TabStash },
		load:    func(m *Model) tea.Cmd { return m.loadStashDiff(0) },
		content: func(msg tea.Msg) viewport.Model { return msg.(stashDiffLoadedMsg).content },
		panel:   func(m *Model) *viewport.Model { return &m.stashDiffView },
	},
}

func TestDiffsArriveRendered(t *testing.T) {
	for _, kind := range diffKinds {
		t.Run(kind.name, func(t *testing.T) {
			diff := git.Diff{Text: "@@ -1 +1,2 @@\n+first\n+second\n", StoppedAt: git.DiffLimitLines}
			m := newDiffModel(&fakeDiffGit{diff: diff})
			kind.open(&m)
			_ = m.View() // sizes the panels
			panel := kind.panel(&m)
			panel.SetContent(strings.Repeat("previous\n", 200))
			panel.GotoBottom()
			width, height := panel.Width, panel.Height

			msg := kind.load(&m)()
			content := kind.content(msg)
			if got, want := content.TotalLineCount(), strings.Count(renderDiff(diff), "\n")+1; got != want {
				t.Errorf("message carries %d rendered lines, want %d", got, want)
			}

			m.HandleInternalMsg(msg)
			if panel.YOffset != 0 || panel.Width != width || panel.Height != height {
				t.Errorf("panel at %d, %dx%d; want the top at %dx%d", panel.YOffset, panel.Width, panel.Height, width, height)
			}
			for _, size := range []int{160, 90, 200} {
				m.SetSize(size, 40)
				view := m.View()
				for _, want := range []string{"1 + first", "2 + second", "… diff truncated after 20,000 lines"} {
					if !strings.Contains(view, want) {
						t.Errorf("width %d: view does not contain %q:\n%s", size, want, view)
					}
				}
			}
		})
	}
}

// Applying a loaded diff must not do work that grows with the diff.
func TestApplyingDiffDoesNoWorkPerLine(t *testing.T) {
	for _, kind := range diffKinds {
		t.Run(kind.name, func(t *testing.T) {
			m := newDiffModel(&fakeDiffGit{diff: git.Diff{Text: strings.Repeat("+line\n", 2000)}})
			msg := kind.load(&m)()
			if allocs := testing.AllocsPerRun(10, func() { m.HandleInternalMsg(msg) }); allocs > 20 {
				t.Errorf("handler made %.0f allocations for 2000 lines", allocs)
			}
			if got := kind.panel(&m).TotalLineCount(); got < 2000 {
				t.Errorf("panel has %d lines", got)
			}
		})
	}
}

func TestLoadDiffUsesSelectedChangeAndSessionContext(t *testing.T) {
	g := &fakeDiffGit{diff: git.Diff{Text: "@@ -1 +1 @@\n+loaded line\n"}}
	m := newDiffModel(g)
	m.HandleInternalMsg(m.moveFileCursor(1)())
	if g.change != m.changes[1] || g.path != "/repo" {
		t.Errorf("requested %q %#v, want the selected change", g.path, g.change)
	}
	if g.ctx == nil || g.ctx.Value(sessionKey{}) != "manage" {
		t.Error("diff did not run with the session context")
	}
	if view := m.View(); !strings.Contains(view, "loaded line") {
		t.Errorf("diff not rendered:\n%s", view)
	}
}

func TestLoadDiffErrorIsRenderedSanitised(t *testing.T) {
	m := newDiffModel(&fakeDiffGit{err: errors.New("fatal: bad \x1b[2Jname")})
	m.HandleInternalMsg(m.moveFileCursor(1)())
	if m.diffErr == nil || m.diffLoaded {
		t.Fatalf("diffErr = %v, diffLoaded = %v; want a visible failure", m.diffErr, m.diffLoaded)
	}
	view := m.View()
	if !strings.Contains(view, "fatal: bad ?[2Jname") || strings.Contains(view, "\x1b[2J") {
		t.Errorf("error not rendered sanitised: %q", view)
	}
}

func TestEmptyDiffIsNotAnError(t *testing.T) {
	m := newDiffModel(&fakeDiffGit{})
	m.HandleInternalMsg(m.moveFileCursor(1)())
	if m.diffErr != nil || !m.diffLoaded {
		t.Errorf("diffErr = %v, diffLoaded = %v; want a loaded empty diff", m.diffErr, m.diffLoaded)
	}
}

func TestStaleDiffResultsAreIgnored(t *testing.T) {
	g := &fakeDiffGit{err: errors.New("stale failure")}
	m := newDiffModel(g)
	older := m.loadDiff(m.changes[0])()
	g.err, g.diff.Text = nil, "+current\n"
	current := m.loadDiff(m.changes[0])()
	m.HandleInternalMsg(older)
	if m.diffErr != nil || m.diffLoaded {
		t.Error("result of an older request was applied")
	}
	m.HandleInternalMsg(current)
	if !m.diffLoaded {
		t.Error("current result was not applied")
	}

	m = newDiffModel(g)
	otherSession := m.loadDiff(m.changes[0])()
	m.SetContext(context.Background(), 5)
	m.HandleInternalMsg(otherSession)
	if m.diffLoaded {
		t.Error("result of another session was applied")
	}
}

func TestCancelledDiffShowsNoError(t *testing.T) {
	m := newDiffModel(&fakeDiffGit{})
	ctx, cancel := context.WithCancel(context.Background())
	m.SetContext(ctx, 4)
	load := m.moveFileCursor(1)
	cancel()
	m.HandleInternalMsg(load())
	if view := m.View(); m.diffErr != nil || strings.Contains(view, "canceled") {
		t.Errorf("cancellation surfaced: err = %v\n%s", m.diffErr, view)
	}
}
