package ui

import (
	"context"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/yachiko/fossor/internal/git"
	"github.com/yachiko/fossor/internal/ui/common"
	"github.com/yachiko/fossor/internal/ui/mainscreen"
)

// autoRefresh performs the auto-refresh of the selected row and returns its
// undelivered messages.
func (s *scan) autoRefresh() []tea.Msg {
	return collect(s.a.mainScreen.RefreshSelected(s.g))
}

// newSettledScan returns a finished scan of /repo with an empty status line.
func newSettledScan(t *testing.T, g *remoteGit) *scan {
	t.Helper()
	s := newScan(t, g, "/repo")
	s.send(s.fetchResult("/repo"))
	s.complete()
	return s
}

func TestAutoRefreshUpdatesRemoteError(t *testing.T) {
	g := newRemoteGit()
	s := newSettledScan(t, g)
	s.assertReason("/repo", "")
	seq := s.a.statusSeq
	refresh := func(err error) {
		t.Helper()
		g.fetchErr["/repo"] = err
		fetches, reads := g.fetchCount(), g.reads
		for _, msg := range s.autoRefresh() {
			s.send(msg)
		}
		if g.fetchCount() != fetches+1 || g.reads != reads+1 {
			t.Errorf("auto-refresh made %d fetches and %d status reads, want one each", g.fetchCount()-fetches, g.reads-reads)
		}
		if s.a.statusSeq != seq {
			t.Error("auto-refresh showed a transient message")
		}
	}

	refresh(errOffline)
	s.assertReason("/repo", "offline")
	assertExactStatus(t, s.a, "repo: offline")
	refresh(errTimeout)
	s.assertReason("/repo", errTimeout.Error())
	refresh(nil)
	s.assertReason("/repo", "")
	assertExactStatus(t, s.a, "")
}

func TestAutoRefreshClearsErrorOfUserFetch(t *testing.T) {
	g := newRemoteGit()
	s := newSettledScan(t, g)
	g.fetchErr["/repo"] = errOffline
	s.act("f", "/repo")
	s.assertReason("/repo", "offline")
	g.fetchErr["/repo"] = nil
	for _, msg := range s.autoRefresh() {
		s.send(msg)
	}
	s.assertReason("/repo", "")
}

// The user's fetch runs after the auto-refresh, so it decides in any order.
func TestUserOperationOverridesOlderAutoRefresh(t *testing.T) {
	for _, key := range []string{"f", "p", "F", "P"} {
		for _, userFails := range []bool{true, false} {
			for _, userFirst := range []bool{true, false} {
				g := newRemoteGit()
				s := newSettledScan(t, g)
				refreshErr, userErr, want := errOffline, error(nil), ""
				if userFails {
					refreshErr, userErr, want = nil, errTimeout, errTimeout.Error()
				}
				g.fetchErr["/repo"] = refreshErr
				refreshed := s.autoRefresh()
				g.fetchErr["/repo"] = userErr
				results := [][]tea.Msg{refreshed, s.action(key, "/repo")}
				if userFirst {
					results[0], results[1] = results[1], results[0]
				}
				for _, msgs := range results {
					for _, msg := range msgs {
						s.send(msg)
					}
				}
				t.Logf("%s, user fails %v, user first %v", key, userFails, userFirst)
				s.assertReason("/repo", want)
			}
		}
	}
}

// An auto-refresh that arrives late must not bring back an older status either.
func TestLateAutoRefreshKeepsNewerStatus(t *testing.T) {
	g := newRemoteGit()
	s := newSettledScan(t, g)
	late := s.autoRefresh()
	s.act("d", "/repo")
	s.act("f", "/repo")
	for _, msg := range late {
		s.send(msg)
	}
	if got := s.a.mainScreen.Repo("/repo").Branch; got != "trunk" {
		t.Errorf("branch = %q, want trunk as read after the user's fetch", got)
	}
}

// A user operation pre-empts an auto-refresh that is still queued, which then
// knows nothing about the remote.
func TestPreemptedAutoRefreshHasNoOutcome(t *testing.T) {
	g := newRemoteGit()
	s := newSettledScan(t, g)
	g.fetchErr["/repo"] = errOffline
	s.act("f", "/repo")
	fetches := g.fetchCount()

	// The coordinator does not tell when the auto-refresh has queued up, so allow
	// it more and more time. If it was late, it ran after the user operation.
	ctx := context.Background()
	for delay := time.Millisecond; ; delay *= 2 {
		if delay > 10*time.Second {
			t.Fatal("auto-refresh was never pre-empted")
		}
		_, _, release, err := s.a.coordinator.Acquire(ctx, "/repo", true)
		if err != nil {
			t.Fatal(err)
		}
		refreshed, userDone := make(chan []tea.Msg), make(chan struct{})
		go func() { refreshed <- s.autoRefresh() }()
		time.Sleep(delay)
		go func() {
			defer close(userDone)
			_, _, _ = s.a.coordinator.Run(ctx, "/repo", true, func(context.Context) error { return nil })
		}()
		time.Sleep(delay)
		release()
		msgs := <-refreshed
		<-userDone
		if g.fetchCount() != fetches {
			fetches = g.fetchCount()
			continue
		}
		for _, msg := range msgs {
			if update, ok := msg.(common.RepoUpdatedMsg); !ok || update.Verified || update.RemoteError || update.Revision != 0 {
				t.Errorf("message = %#v, want an update without an outcome", msg)
			}
			s.send(msg)
		}
		s.assertReason("/repo", "offline")
		return
	}
}

func TestAutoRefreshStopsSilentlyOnQuit(t *testing.T) {
	g := newRemoteGit()
	s := newSettledScan(t, g)
	s.update(common.QuitMsg{})
	for _, msg := range s.autoRefresh() {
		if msg != nil {
			t.Errorf("auto-refresh after quitting returned %#v", msg)
		}
	}
}

// Under --no-fetch the auto-refresh still fetches and re-reads the row, but does
// not judge the remote.
func TestAutoRefreshUnderNoFetchKeepsState(t *testing.T) {
	g := newRemoteGit()
	s := newSettledScan(t, g)
	s.a.noFetch = true
	g.fetched = make(map[string]bool)
	s.a.mainScreen.UpdateRepo(git.RepoInfo{Path: "/repo", Name: "repo"})

	g.fetchErr["/repo"] = errOffline
	fetches := g.fetchCount()
	for _, msg := range s.autoRefresh() {
		s.send(msg)
	}
	s.assertState("/repo", mainscreen.Verified)

	s.act("f", "/repo")
	g.fetchErr["/repo"] = nil
	for _, msg := range s.autoRefresh() {
		s.send(msg)
	}
	s.assertReason("/repo", "offline")
	if n := g.fetchCount() - fetches; n != 3 {
		t.Errorf("fetched %d times, want once per refresh and once for the user", n)
	}
	if row := s.a.mainScreen.Repo("/repo"); row.Behind != 3 {
		t.Errorf("row = %+v, want the counts after the fetch", row)
	}
}

func TestRefreshTickRespectsNoAutoRefresh(t *testing.T) {
	useTempCache(t)
	for _, disabled := range []bool{false, true} {
		a := NewApp(newRemoteGit(), t.TempDir(), false, false, disabled, "")
		want := 3 // discovery, spinner, auto-refresh timer
		if disabled {
			want = 2
		}
		if got := batchLen(a.Init()); got != want {
			t.Errorf("no auto-refresh %v: Init starts %d commands, want %d", disabled, got, want)
		}
		a.cancelApp()
	}
}
