package ui

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/yachiko/fossor/internal/git"
	"github.com/yachiko/fossor/internal/ui/common"
	"github.com/yachiko/fossor/internal/ui/mainscreen"
)

// marker stands for every secret in these tests and must never be shown.
const marker = "EXAMPLE-TOKEN"

// leakProbe drives an App that runs real git against a server which refuses
// every request, and looks for marker in each message and frame.
type leakProbe struct {
	t      *testing.T
	a      *App
	path   string // the repository
	home   string
	cache  string
	frames []string
}

func newLeakProbe(t *testing.T) *leakProbe {
	t.Helper()
	p := &leakProbe{t: t, home: t.TempDir(), cache: useTempCache(t)}
	instantFollowUps(t)
	for name, value := range map[string]string{
		"HOME": p.home, "USERPROFILE": p.home, "FOSSOR_DEBUG": "1", "LC_ALL": "C",
		"GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_NOSYSTEM": "1", "NO_PROXY": "*", "no_proxy": "*",
	} {
		t.Setenv(name, value)
	}

	// Git itself hides userinfo in some of its messages, but never what a server
	// says. The words "could not lock" start the recovery that writes the debug log.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprintf(w, "could not lock http://user:%s@%s%s\n", marker, r.Host, r.URL)
	}))
	t.Cleanup(server.Close)

	root := t.TempDir()
	p.path = filepath.Join(root, "repo")
	remote := strings.Replace(server.URL, "://", "://user:"+marker+"@", 1) + "/org/repo.git?private_token=" + marker
	for _, args := range [][]string{
		{"init", "--quiet", "--initial-branch=main", p.path},
		{"-C", p.path, "-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "--quiet", "--allow-empty", "-m", "first"},
		{"-C", p.path, "remote", "add", "origin", remote},
		{"-C", p.path, "config", "branch.main.remote", "origin"},
		{"-C", p.path, "config", "branch.main.merge", "refs/heads/main"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	// Without fossor in between, git does show both kinds of secret.
	out, _ := exec.Command("git", "-C", p.path, "fetch").CombinedOutput()
	for _, secret := range []string{"user:" + marker + "@", "private_token=" + marker} {
		if !strings.Contains(string(out), secret) {
			t.Fatalf("git fetch printed %q, want it to contain %q", out, secret)
		}
	}

	p.a = NewApp(git.NewExecGit(), root, false, false, true, "")
	p.update(tea.WindowSizeMsg{Width: 250, Height: 30})
	return p
}

// update delivers msg and checks the frame that follows.
func (p *leakProbe) update(msg tea.Msg) tea.Cmd {
	p.t.Helper()
	_, cmd := p.a.Update(msg)
	frame := p.a.View()
	if strings.Contains(frame, marker) {
		p.t.Errorf("frame after %T shows the secret:\n%s", msg, frame)
	}
	p.frames = append(p.frames, frame)
	return cmd
}

// run delivers everything cmd leads to.
func (p *leakProbe) run(cmd tea.Cmd) {
	p.t.Helper()
	for _, msg := range collect(cmd) {
		if text := fmt.Sprintf("%+v", msg); strings.Contains(text, marker) {
			p.t.Errorf("message contains the secret: %T%s", msg, text)
		}
		p.run(p.update(msg))
	}
}

// discover runs a complete scan, in which the fetch fails.
func (p *leakProbe) discover() {
	p.t.Helper()
	p.run(p.a.startDiscovery())
}

func (p *leakProbe) assertShown(want string) {
	p.t.Helper()
	for _, frame := range p.frames {
		if strings.Contains(frame, want) {
			return
		}
	}
	p.t.Errorf("no frame contains %q; last one:\n%s", want, p.frames[len(p.frames)-1])
}

func (p *leakProbe) assertFilesClean() {
	p.t.Helper()
	p.a.flushCache()
	for _, path := range []string{p.cache, filepath.Join(p.home, ".cache", "fossor", "debug.log")} {
		data, err := os.ReadFile(path)
		if err != nil {
			p.t.Error(err)
		} else if strings.Contains(string(data), marker) || !strings.Contains(string(data), p.path) {
			p.t.Errorf("%s = %q, want an entry for the repository without the secret", filepath.Base(path), data)
		}
	}
}

func TestCredentialsNeverLeaveGitErrors(t *testing.T) {
	press := func(key string) func(*leakProbe) {
		return func(p *leakProbe) { p.run(pressKey(p.a, key)) }
	}
	for _, tc := range []struct {
		name string
		run  func(*leakProbe)
		want string // shown at some point, to prove that the error was displayed
	}{
		{"discovery", func(*leakProbe) {}, "repo: repository 'http://"},
		{"pull", press("p"), "pull repo: remote: could not lock http://***@"},
		{"fetch", press("f"), "fetch repo: remote: could not lock http://***@"},
		{"bulk pull", press("P"), "Bulk pull complete: 0 ok, 1 failed (repo)"},
		{"bulk fetch", press("F"), "Bulk fetch complete: 0 ok, 1 failed (repo)"},
		{"retried discovery fetch", func(p *leakProbe) {
			p.run(p.update(common.RepoDiscoveredMsg{Path: p.path, Skipped: true, DiscoveryGeneration: p.a.discoveryGeneration, Ch: closedDiscovery()}))
		}, "repo: repository 'http://"},
		{"auto-refresh", func(p *leakProbe) { p.run(p.a.mainScreen.RefreshSelected(p.a.git)) }, "repo: repository 'http://"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newLeakProbe(t)
			p.discover()
			if tc.name != "discovery" {
				// Only what the operation itself shows and logs counts.
				p.frames = nil
				p.a.mainScreen.SetVerification(p.path, mainscreen.Verified)
			}
			// An abandoned lock, whose removal is logged.
			if err := os.RemoveAll(filepath.Join(p.home, ".cache")); err != nil {
				t.Fatal(err)
			}
			lock := filepath.Join(p.path, ".git", "index.lock")
			if err := os.WriteFile(lock, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			old := time.Now().Add(-time.Hour)
			if err := os.Chtimes(lock, old, old); err != nil {
				t.Fatal(err)
			}
			if tc.name == "discovery" {
				p.discover()
			}
			tc.run(p)

			p.assertShown(tc.want)
			if reason := p.a.mainScreen.RemoteErrorReason(p.path); !strings.HasSuffix(reason, "/org/repo.git?private_token=***' not found") {
				t.Errorf("reason = %q, want the redacted URL", reason)
			}
			p.assertFilesClean()
		})
	}
}

// The error of a failed open command comes from no git process, so the app
// redacts it when it shows it.
func TestOpenFailureIsRedacted(t *testing.T) {
	a := newBulkApp(t, &bulkGit{}, "repo")
	err := exec.Command("https://user:" + marker + "@example.org/editor").Run()
	if err == nil || !strings.Contains(err.Error(), marker) {
		t.Fatalf("err = %v, want one that repeats the command", err)
	}
	a.Update(common.OperationResultMsg{RepoName: "repo", Op: "open", Err: err})
	assertStatus(t, a, "open repo: ")
	assertStatus(t, a, "https://***@example.org/editor")
	if strings.Contains(a.View(), marker) {
		t.Errorf("frame shows the secret:\n%s", a.View())
	}
}
