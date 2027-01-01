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
