package git

import (
	"context"
	"errors"
	"testing"
	"time"
)

// shortenRemoteTimeouts applies to discoveries that end before the test does.
func shortenRemoteTimeouts(t *testing.T, limit time.Duration) {
	t.Helper()
	oldFetch, oldQuery := fetchTimeout, queryTimeout
	fetchTimeout, queryTimeout = limit, limit
	t.Cleanup(func() { fetchTimeout, queryTimeout = oldFetch, oldQuery })
}

func TestSubcommand(t *testing.T) {
	for want, args := range map[string][]string{
		"fetch":     {"-c", "http.lowSpeedLimit=1000", "-c", "a=b", "fetch", "--prune"},
		"status":    {"--no-optional-locks", "status", "--porcelain=v2"},
		"ls-remote": {"ls-remote", "--symref"},
		"command":   {"--version"},
	} {
		if got := subcommand(args); got != want {
			t.Errorf("subcommand(%q) = %q, want %q", args, got, want)
		}
	}
}

func TestBoundRemoteCall(t *testing.T) {
	hang := func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
	err := boundRemoteCall(context.Background(), time.Millisecond, "fetch from fork", hang)
	if !errors.Is(err, context.DeadlineExceeded) || err.Error() != "fetch from fork timed out after 1ms" {
		t.Errorf("err = %v, want the timeout in user terms", err)
	}
	refused := errors.New("connection refused")
	if err := boundRemoteCall(context.Background(), time.Minute, "fetch", func(context.Context) error { return refused }); err != refused {
		t.Errorf("err = %v, want %v unchanged", err, refused)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := boundRemoteCall(canceled, time.Minute, "fetch", hang); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want cancellation", err)
	}
}

func TestRemoteHost(t *testing.T) {
	tests := []struct{ url, want string }{
		{"https://example.com/team/repo.git", "example.com"},
		{"https://Example.COM:8443/repo", "example.com"},
		{"https://user:p%40ss@example.com/repo", "example.com"},
		{"https://user:p@ss@example.com:443/repo", "example.com"},
		{"https://example.com", "example.com"},
		{"https://example.com?x=a@b", "example.com"},
		{"ssh://git@example.com:2222/repo", "example.com"},
		{"ssh://git@[2001:db8::1]:22/repo", "2001:db8::1"},
		{"http://[::1]:8080/repo", "::1"},
		{"git://example.com/repo", "example.com"},
		{"git@example.com:team/repo.git", "example.com"},
		{"example.com:repo", "example.com"},
		{"work:repo", "work"}, // an SSH config alias
		{"git@example.com:/abs/a@b:c", "example.com"},
		{"[::1]:repo", "::1"},
		{"git@[2001:db8::1]:team/repo", "2001:db8::1"},
		{"[git@example.com:2222]:repo", "example.com"},
		{"codecommit::https://example.com/repo", "example.com"},
		{"ext::sh -c foo", ""},
		{"file:///srv/repo", ""},
		{"FILE://server/repo", ""},
		{"/srv/repo", ""},
		{"/srv/odd:name", ""},
		{"../repo", ""},
		{"./odd:name", ""},
		{"repo", ""},
		{".", ""},
		{`C:\src\repo`, ""},
		{"C:/src/repo", ""},
		{"c:repo", ""},
		{`\\server\share\repo`, ""},
		{"", ""},
		{"://", ""},
		{"https://", ""},
		{"https://[::1", "::1"},
		{":repo", ""},
	}
	for _, tt := range tests {
		if got := remoteHost(tt.url); got != tt.want {
			t.Errorf("remoteHost(%q) = %q, want %q", tt.url, got, tt.want)
		}
	}
}

func TestHostHealth(t *testing.T) {
	timeout := &remoteTimeoutError{call: "fetch from origin", after: time.Second}
	stalled := errors.New("fatal: unable to access 'http://h/': Operation too slow. Less than 1000 bytes/sec transferred the last 10 seconds: exit status 128")
	sshTimeout := errors.New("ssh: connect to host h port 22: Connection timed out: exit status 128")
	denied := errors.New("git@h: Permission denied (publickey)")
	tests := []struct {
		name    string
		results []error
		want    bool
	}{
		{"one timeout", []error{timeout}, false},
		{"two timeouts", []error{timeout, timeout}, true},
		{"timeouts reported by Git", []error{stalled, sshTimeout}, true},
		{"success in between", []error{timeout, nil, timeout}, false},
		{"answer without HEAD in between", []error{timeout, ErrNoRemoteHEAD, timeout}, false},
		{"late success", []error{timeout, timeout, nil}, false},
		{"fast failures", []error{denied, errors.New("Repository not found"), errors.New("Could not resolve host: h"), context.Canceled}, false},
		{"fast failure does not reset", []error{timeout, denied, timeout}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hosts := newHostHealth()
			for _, err := range tt.results {
				hosts.observe("h", err)
				hosts.observe("", err)
			}
			if got := hosts.unresponsive("h"); got != tt.want {
				t.Errorf("unresponsive = %v, want %v", got, tt.want)
			}
			if hosts.unresponsive("other") || hosts.unresponsive("") {
				t.Error("another host or a local remote is unresponsive too")
			}
		})
	}
}

// A URL in place of a remote name may contain credentials.
func TestRemoteTargetLabelHidesURL(t *testing.T) {
	g := &discoveryTestGit{remoteURL: noRemotes}
	for name, want := range map[string]string{
		"https://user:secret@example.com/repo": "example.com",
		"../secret":                            "a local path",
	} {
		target, err := lookUpRemote(context.Background(), g, "/repo", name)
		if err != nil || target.label() != want {
			t.Errorf("label = %q, err = %v; want %q", target.label(), err, want)
		}
	}
}
