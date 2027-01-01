package ui

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/yachiko/fossor/internal/git"
	"github.com/yachiko/fossor/internal/ui/common"
	"github.com/yachiko/fossor/internal/ui/mainscreen"
)

var errTimeout = errors.New("fetch from origin timed out after 30s")

func (s *scan) selectRow(path string) {
	s.t.Helper()
	pressKey(s.a, "g")
	for range s.a.mainScreen.Repos {
		if repo, _ := s.a.mainScreen.SelectedRepo(); repo.Path == path {
			return
		}
		pressKey(s.a, "j")
	}
	s.t.Fatalf("cannot select %s", path)
}

// assertReason checks the stored reason and that it exists only with the state
// it explains.
func (s *scan) assertReason(path, want string) {
	s.t.Helper()
	if got := s.a.mainScreen.RemoteErrorReason(path); got != want {
		s.t.Errorf("%s reason = %q, want %q", path, got, want)
	}
	state := mainscreen.Verified
	if want != "" {
		state = mainscreen.RemoteError
	}
	s.assertState(path, state)
}

func TestReasonFollowsSelection(t *testing.T) {
	g := newRemoteGit()
	g.fetchErr["/api"] = errTimeout
	g.fetchErr["/web"] = errOffline
	s := newScan(t, g, "/api", "/db", "/web")
	for _, path := range []string{"/api", "/db", "/web"} {
		s.send(s.fetchResult(path))
	}
	s.selectRow("/api")
	s.update(common.DiscoveryCompleteMsg{Complete: true, DiscoveryGeneration: 1})
	assertExactStatus(t, s.a, "Scan complete: 3 repos")
	s.update(common.StatusClearMsg{Seq: s.a.statusSeq})

	assertExactStatus(t, s.a, "api: fetch from origin timed out after 30s")
	pressKey(s.a, "j")
	assertExactStatus(t, s.a, "")
	pressKey(s.a, "j")
	assertExactStatus(t, s.a, "web: offline")
	pressKey(s.a, "g")
	assertExactStatus(t, s.a, "api: fetch from origin timed out after 30s")
}

func TestReasonSharesLineWithProgress(t *testing.T) {
	g := newRemoteGit()
	g.fetchErr["/api"] = errTimeout
	s := newScan(t, g, "/api", "/db")
	s.send(s.fetchResult("/api"))
	s.selectRow("/api")
	assertProgress(t, s.a, "Refreshing remotes: 1/2 · api: fetch from origin timed out after 30s")

	// When both do not fit, the reason is cut and the progress stays.
	s.update(tea.WindowSizeMsg{Width: 45, Height: 30})
	assertProgress(t, s.a, "Refreshing remotes: 1/2 · api: fetch")
	assertStatus(t, s.a, "…")
	s.update(tea.WindowSizeMsg{Width: 120, Height: 30})

	s.selectRow("/db")
	assertProgress(t, s.a, "Refreshing remotes: 1/2")
	if line := ansi.Strip(statusLine(t, s.a)); strings.Contains(line, "·") {
		t.Errorf("status line = %q, want progress only", line)
	}
}

func TestTransientMessageHidesReason(t *testing.T) {
	g := newRemoteGit()
	g.fetchErr["/api"] = errTimeout
	s := newScan(t, g, "/api")
	s.send(s.fetchResult("/api"))
	s.complete()
	const reason = "api: fetch from origin timed out after 30s"
	assertExactStatus(t, s.a, reason)

	clearOld := mustSchedule(t, s.a, common.OperationResultMsg{RepoName: "db", Op: "open"})
	clearNew := mustSchedule(t, s.a, common.OperationResultMsg{RepoName: "web", Op: "open"})
	s.update(clearOld)
	assertExactStatus(t, s.a, "open web: done")
	s.update(clearNew)
	assertExactStatus(t, s.a, reason)
}

func TestReasonIsClearedAndReplaced(t *testing.T) {
	for _, key := range []string{"f", "p", "F", "P"} {
		t.Run(key, func(t *testing.T) {
			g := newRemoteGit()
			g.fetchErr["/repo"] = errTimeout
			s := newScan(t, g, "/repo")
			s.send(s.fetchResult("/repo"))
			s.complete()
			s.assertReason("/repo", errTimeout.Error())

			g.fetchErr["/repo"] = errOffline
			s.act(key, "/repo")
			s.assertReason("/repo", "offline")

			g.fetchErr["/repo"] = nil
			s.act(key, "/repo")
			s.assertReason("/repo", "")
			assertExactStatus(t, s.a, "")
		})
	}
}

func TestFollowUpFetchSetsReason(t *testing.T) {
	for _, err := range []error{errOffline, nil} {
		g := newRemoteGit()
		g.fetchErr["/repo"] = err
		s := newScan(t, g, "/repo")
		s.send(s.skipped("/repo"))
		s.complete()
		want := ""
		if err != nil {
			want = err.Error()
		}
		s.assertReason("/repo", want)
	}
}

// A successful fetch that a local action overtook clears the reason only through
// its follow-up read.
func TestOvertakenSuccessClearsReason(t *testing.T) {
	g := newRemoteGit()
	s := newScan(t, g, "/repo")
	g.fetchErr["/repo"] = errTimeout
	s.act("f", "/repo")
	s.assertReason("/repo", errTimeout.Error())
	g.fetchErr["/repo"] = nil
	s.send(s.fetchResult("/repo"))
	s.complete()
	s.assertReason("/repo", "")
}

// The reason belongs to the later of two fetches, in any delivery order.
func TestReasonBelongsToLaterFetch(t *testing.T) {
	for _, key := range []string{"f", "F"} {
		for _, errs := range [][2]error{{errTimeout, errOffline}, {errTimeout, nil}, {nil, errOffline}} {
			for _, userLater := range []bool{true, false} {
				for _, laterFirst := range []bool{true, false} {
					t.Run(fmt.Sprintf("%s/%v then %v/user later %v/later delivered first %v", key, errs[0], errs[1], userLater, laterFirst), func(t *testing.T) {
						g := newRemoteGit()
						s := newScan(t, g, "/repo")
						var results [2][]tea.Msg
						for i, err := range errs {
							g.fetchErr["/repo"] = err
							if userLater == (i == 1) {
								results[i] = s.action(key, "/repo")
							} else {
								results[i] = []tea.Msg{s.fetchResult("/repo")}
							}
						}
						if laterFirst {
							results[0], results[1] = results[1], results[0]
						}
						for _, msgs := range results {
							for _, msg := range msgs {
								s.send(msg)
							}
						}
						s.complete()
						want := ""
						if errs[1] != nil {
							want = errs[1].Error()
						}
						s.assertReason("/repo", want)
					})
				}
			}
		}
	}
}

// The manage view reports a failure without its error.
func TestUnexplainedFailureReplacesReason(t *testing.T) {
	g := newRemoteGit()
	g.fetchErr["/repo"] = errTimeout
	s := newScan(t, g, "/repo")
	s.send(s.fetchResult("/repo"))
	s.complete()
	s.send(common.RepoUpdatedMsg{Repo: s.a.mainScreen.Repo("/repo"), RemoteError: true, Source: common.RepoUpdateUserAction})
	s.assertReason("/repo", common.RemoteErrorReason(nil))
}

func TestBulkFailuresKeepTheirReasons(t *testing.T) {
	for _, key := range []string{"F", "P"} {
		g := &bulkGit{fail: map[string]error{"/alpha": errTimeout, "/gamma": errOffline}}
		a := newBulkApp(t, g, "alpha", "beta", "gamma")
		deliverBulk(a, startBulk(t, a, key))
		for _, want := range []string{"alpha: fetch from origin timed out after 30s", "", "gamma: offline"} {
			assertExactStatus(t, a, want)
			pressKey(a, "j")
		}
	}
}

func TestPrunedRowLosesReason(t *testing.T) {
	g := newRemoteGit()
	g.fetchErr["/gone"] = errTimeout
	s := newScan(t, g, "/gone", "/kept")
	s.send(s.fetchResult("/gone"))
	s.assertReason("/gone", errTimeout.Error())
	s.a.mainScreen.Prune(map[string]bool{"/kept": true})
	s.assertReason("/gone", "")
}

func TestReasonKeepsFrameHeight(t *testing.T) {
	stderr := "remote: banner\nfatal: unable to access 'https://user:s3cret@example.org/': " +
		"bad\x1b[2J certificate at https://s3cret@example.org/ " + strings.Repeat("very long ", 40) + "\nhint: more\n"
	for _, scanning := range []bool{true, false} {
		g := newRemoteGit()
		g.fetchErr["/two\nlines"] = errors.New(stderr)
		s := newScan(t, g, "/ok", "/two\nlines")
		s.send(s.fetchResult("/two\nlines"))
		if !scanning {
			s.send(s.fetchResult("/ok"))
			s.complete()
		}
		s.selectRow("/two\nlines")
		for _, width := range []int{1, 2, 3, 5, 10, 20, 40, 80, 120, 250} {
			s.a.Update(tea.WindowSizeMsg{Width: width, Height: 30})
			// The same row without its reason: narrow terminals wrap rows by name.
			reason := s.a.mainScreen.RemoteErrorReason("/two\nlines")
			s.a.mainScreen.SetVerification("/two\nlines", mainscreen.RemoteError)
			want := lipgloss.Height(s.a.View())
			s.a.mainScreen.SetRemoteError("/two\nlines", reason)
			view := s.a.View()
			if got := lipgloss.Height(view); got != want {
				t.Errorf("scanning %v, width %d: frame is %d lines, want %d as without a reason", scanning, width, got, want)
			}
			line := statusLine(t, s.a)
			if got := ansi.StringWidth(line); got > width {
				t.Errorf("scanning %v, width %d: message line is %d cells wide", scanning, width, got)
			}
			if width >= 10 && !strings.Contains(line, "…") {
				t.Errorf("scanning %v, width %d: message line %q has no ellipsis", scanning, width, line)
			}
			if strings.Contains(view, "s3cret") || strings.Contains(view, "\x1b[2J") {
				t.Errorf("scanning %v, width %d: unsafe text in\n%q", scanning, width, view)
			}
		}
		if line := ansi.Strip(statusLine(t, s.a)); !strings.Contains(line, "two?lines: bad?[2J certificate at https://***@example.org/ very long") {
			t.Errorf("message line = %q", line)
		}
	}
}

func TestGroupHeaderHasNoReason(t *testing.T) {
	a := newBulkApp(t, &bulkGit{})
	for _, name := range []string{"one", "two"} {
		a.mainScreen.UpdateRepo(git.RepoInfo{Path: "/" + name, Name: name, CommonGitDir: "/family", LinkedWorktree: true})
		a.mainScreen.SetRemoteError("/"+name, "offline")
	}
	pressKey(a, "g")
	assertExactStatus(t, a, "")
	pressKey(a, "j")
	assertExactStatus(t, a, "one: offline")
}
