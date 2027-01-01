package manageview

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/yachiko/fossor/internal/git"
)

// fakeDiffGit answers GetFileDiff only; any other call panics.
type fakeDiffGit struct {
	git.Git
	diff string
	err  error

	ctx    context.Context
	path   string
	change git.ChangeInfo
}

func (g *fakeDiffGit) GetFileDiff(ctx context.Context, path string, change git.ChangeInfo) (git.Diff, error) {
	g.ctx, g.path, g.change = ctx, path, change
	if err := ctx.Err(); err != nil {
		return git.Diff{}, fmt.Errorf("git diff: %w", err)
	}
	return git.Diff{Text: g.diff}, g.err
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
	return m
}

func TestLoadDiffUsesSelectedChangeAndSessionContext(t *testing.T) {
	g := &fakeDiffGit{diff: "@@ -1 +1 @@\n+loaded line\n"}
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
	g.err, g.diff = nil, "+current\n"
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
