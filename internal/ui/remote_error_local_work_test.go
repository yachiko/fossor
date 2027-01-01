package ui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/yachiko/fossor/internal/git"
	"github.com/yachiko/fossor/internal/ui/common"
	"github.com/yachiko/fossor/internal/ui/mainscreen"
)

// What the manage view loads: two changed files and nothing else.

func (g *remoteGit) GetChanges(context.Context, string) ([]git.ChangeInfo, error) {
	return []git.ChangeInfo{
		{DestinationPath: "first.txt", Staged: ' ', Unstaged: 'M'},
		{DestinationPath: "second.txt", Staged: ' ', Unstaged: 'M'},
	}, nil
}

func (g *remoteGit) GetStashes(context.Context, string) ([]git.StashInfo, error) { return nil, nil }

func (g *remoteGit) GetRemote(context.Context, string) (string, error) { return "", nil }

func (g *remoteGit) GetBranches(context.Context, string, string) ([]git.BranchInfo, error) {
	return nil, nil
}

func (s *scan) press(key tea.KeyType) { s.t.Helper(); s.send(tea.KeyMsg{Type: key}) }

// openManage opens the manage view of path with the enter key.
func (s *scan) openManage(path string) {
	s.t.Helper()
	s.selectRow(path)
	s.press(tea.KeyEnter)
	if s.a.screen != screenManage {
		s.t.Fatal("enter did not open the manage view")
	}
}

// assertManageUsable checks on the Status tab of the open manage view whether
// local work is possible, and leaves the view as it was.
func (s *scan) assertManageUsable(want bool) {
	s.t.Helper()
	check := func(what string, got bool) {
		s.t.Helper()
		if got != want {
			s.t.Errorf("%s = %v, want %v", what, got, want)
		}
	}
	s.press(tea.KeyDown)
	moved := false
	for _, line := range strings.Split(ansi.Strip(s.a.View()), "\n") {
		moved = moved || strings.HasPrefix(line, "> ") && strings.Contains(line, "second.txt")
	}
	check("file cursor moves", moved)
	s.press(tea.KeyUp)
	check("submodule update starts", pressKey(s.a, "U") != nil)

	s.press(tea.KeyShiftTab)
	pressKey(s.a, "n")
	opened := strings.Contains(ansi.Strip(s.a.View()), "New branch name...")
	check("branch input opens on the Branches tab", opened)
	if opened {
		s.press(tea.KeyEsc)
	}
	s.press(tea.KeyTab)
	if !strings.Contains(s.a.View(), "first.txt") {
		s.t.Error("tab did not return to the Status tab")
	}
}

func TestRemoteErrorRowAllowsLocalWork(t *testing.T) {
	newFailedScan := func() (*remoteGit, *scan) {
		g := newRemoteGit()
		g.fetchErr["/api"] = errOffline
		s := newScan(t, g, "/api", "/web")
		s.send(s.fetchResult("/api"))
		s.send(s.fetchResult("/web"))
		s.complete()
		s.assertReason("/api", "offline")
		return g, s
	}

	g, s := newFailedScan()
	s.act("d", "/api")
	if got := g.branches["/api"]; got != "main" {
		t.Errorf("d switched to %q, want main", got)
	}
	s.assertReason("/api", "offline")

	g, s = newFailedScan()
	s.run(pressKey(s.a, "D"))
	if g.branches["/api"] != "main" || g.branches["/web"] != "trunk" {
		t.Errorf("D switched %v, want both repos", g.branches)
	}
	s.assertReason("/api", "offline")

	_, s = newFailedScan()
	s.openManage("/api")
	s.assertManageUsable(true)
}

// An auto-refresh can still be running when the manage view is opened.
func TestAutoRefreshOutcomeLeavesManageViewUsable(t *testing.T) {
	g := newRemoteGit()
	s := newSettledScan(t, g)
	s.openManage("/repo")
	s.assertManageUsable(true)
	seq := s.a.statusSeq

	// The outcomes arrive while the user is typing a branch name.
	s.press(tea.KeyShiftTab)
	pressKey(s.a, "n")
	pressKey(s.a, "fix")
	for _, tc := range []struct {
		err    error
		reason string
		typed  string
	}{{errOffline, "offline", "fix1"}, {nil, "", "fix12"}, {errTimeout, errTimeout.Error(), "fix123"}} {
		g.fetchErr["/repo"] = tc.err
		for _, msg := range s.autoRefresh() {
			s.send(msg)
		}
		s.assertReason("/repo", tc.reason)
		pressKey(s.a, tc.typed[len(tc.typed)-1:])
		if view := ansi.Strip(s.a.View()); !strings.Contains(view, tc.typed) {
			t.Errorf("branch input lost its text %q:\n%s", tc.typed, view)
		}
	}
	s.press(tea.KeyEsc)
	s.press(tea.KeyTab)
	s.assertManageUsable(true)
	if s.a.statusSeq != seq {
		t.Error("auto-refresh showed a transient message")
	}

	s.press(tea.KeyEsc)
	assertExactStatus(t, s.a, "repo: "+errTimeout.Error())
}

// The manage view locks itself when its own fetch fails, one message before the
// row learns about the failure. No key may be lost in between.
func TestFailedFetchInManageViewDoesNotLockIt(t *testing.T) {
	g := newRemoteGit()
	s := newSettledScan(t, g)
	s.openManage("/repo")
	s.failManageFetch(func() { s.assertManageUsable(true) })
	s.assertState("/repo", mainscreen.RemoteError)
	s.assertManageUsable(true)
}

// failManageFetch lets the manage view's own fetch fail before it starts git.
// It calls beforeUpdate when the view knows the failure and the row does not.
func (s *scan) failManageFetch(beforeUpdate func()) {
	s.t.Helper()
	s.a.cancelManage()
	updates := 0
	var deliver func(tea.Cmd)
	deliver = func(cmd tea.Cmd) {
		for _, msg := range collect(cmd) {
			if update, ok := msg.(common.RepoUpdatedMsg); ok {
				updates++
				if !update.RemoteError {
					s.t.Errorf("update = %+v, want a remote error", update)
				}
				beforeUpdate()
			}
			deliver(s.update(msg))
		}
	}
	deliver(pressKey(s.a, "f"))
	if updates != 1 {
		s.t.Fatalf("failed fetch updated the row %d times, want once", updates)
	}
}

func TestUnreadRowStaysLocked(t *testing.T) {
	newCachedRow := func(noFetch bool) (*remoteGit, *scan) {
		g := newRemoteGit()
		s := newScan(t, g)
		s.a.noFetch = noFetch
		s.a.mainScreen.AddCachedRepo(git.RepoInfo{Path: "/repo", Name: "repo", Branch: "topic", DefaultBranch: "main"})
		return g, s
	}

	g, s := newCachedRow(false)
	for _, key := range []string{"d", "D", "P", "F"} {
		s.run(pressKey(s.a, key))
	}
	if len(g.branches) != 0 || g.fetchCount() != 0 {
		t.Errorf("unread row was acted on: switched %v, %d fetches", g.branches, g.fetchCount())
	}

	for _, tc := range []struct {
		name    string
		noFetch bool
		unlock  func(*scan)
		want    mainscreen.VerificationState
	}{
		{"local status read", false, func(s *scan) { s.send(s.result("/repo", true)) }, mainscreen.Checking},
		{"local status read under --no-fetch", true, func(s *scan) { s.send(s.result("/repo", true)) }, mainscreen.Verified},
		{"fetch fails", false, func(s *scan) { s.failManageFetch(func() { s.assertManageUsable(false) }) }, mainscreen.RemoteError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, s := newCachedRow(tc.noFetch)
			s.openManage("/repo")
			s.assertManageUsable(false)
			tc.unlock(s)
			s.assertState("/repo", tc.want)
			s.assertManageUsable(true)
		})
	}
}

func TestFailedFetchUnderNoFetchKeepsRowUsable(t *testing.T) {
	g := newRemoteGit()
	g.fetchErr["/repo"] = errOffline
	s := newScan(t, g)
	s.a.noFetch = true
	s.send(s.result("/repo", true))
	s.complete()
	s.assertReason("/repo", "")

	s.act("f", "/repo")
	s.assertReason("/repo", "offline")
	s.openManage("/repo")
	s.assertManageUsable(true)
	s.press(tea.KeyEsc)
	s.act("d", "/repo")
	if got := g.branches["/repo"]; got != "main" {
		t.Errorf("d switched to %q, want main", got)
	}
}
