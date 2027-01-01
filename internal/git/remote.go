package git

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// These bound remote calls nobody explicitly asked for, so an unresponsive remote
// cannot hold up a scan. A normal round trip takes about half a second.
// User-initiated fetch, pull and push are never cut short.
const (
	backgroundFetchTimeout = 30 * time.Second
	backgroundQueryTimeout = 15 * time.Second
)

// Package-level so tests can shorten them.
var (
	fetchTimeout = backgroundFetchTimeout
	queryTimeout = backgroundQueryTimeout
)

// stallOptions make Git abandon a background HTTP(S) transfer that stays below
// 1,000 bytes/s for 10 seconds, including a server that accepts the request and
// never answers. They do not cover connecting, which the timeouts above bound,
// and other transports ignore them. Values the user sets for one URL or in
// GIT_HTTP_LOW_SPEED_* take precedence.
var stallOptions = []string{
	"-c", "http.lowSpeedLimit=1000",
	"-c", "http.lowSpeedTime=10",
}

// remoteTimeoutError reports a background remote call that reached its limit.
type remoteTimeoutError struct {
	call  string
	after time.Duration
}

func (e *remoteTimeoutError) Error() string {
	return fmt.Sprintf("%s timed out after %s", e.call, e.after)
}

func (e *remoteTimeoutError) Unwrap() error { return context.DeadlineExceeded }

// boundRemoteCall runs fn for at most limit. call describes it in the error.
func boundRemoteCall(ctx context.Context, limit time.Duration, call string, fn func(context.Context) error) error {
	bounded, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	err := fn(bounded)
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		return &remoteTimeoutError{call: call, after: limit}
	}
	return err
}

// remoteTarget is a remote that background work may contact.
type remoteTarget struct {
	name string
	host string // empty for a local remote or if unknown
}

// resolveRemote finds the remote that background work on repo contacts, or
// returns ErrNoSuchRemote. fetchRemote only guesses the name: it is wrong for a
// remote or local upstream branch containing "/" and for a remote-tracking ref
// outside refs/remotes/<remote>/. Git is asked only when no remote has that name.
//
// A branch tracking a local one fetches ".", as a bare `git fetch` would.
func resolveRemote(ctx context.Context, g Git, repo RepoInfo) (remoteTarget, error) {
	target, err := lookUpRemote(ctx, g, repo.Path, repo.fetchRemote())
	if repo.Upstream == "" || !errors.Is(err, ErrNoSuchRemote) {
		return target, err
	}
	name, nameErr := g.UpstreamRemote(ctx, repo.Path, repo.Branch)
	if nameErr != nil || name == "" {
		return target, err
	}
	return lookUpRemote(ctx, g, repo.Path, name)
}

// lookUpRemote fails only with ErrNoSuchRemote. Any other problem is left for the
// remote call itself to report.
func lookUpRemote(ctx context.Context, g Git, path, name string) (remoteTarget, error) {
	target := remoteTarget{name: name}
	if name == "." {
		return target, nil
	}
	url, err := g.RemoteURL(ctx, path, name)
	if errors.Is(err, ErrNoSuchRemote) {
		return target, err
	}
	if err == nil {
		target.host = remoteHost(url)
	}
	return target, nil
}

// BackgroundFetch fetches the remote repo tracks on behalf of auto-refresh,
// bounded by backgroundFetchTimeout. Without that remote it does nothing.
func BackgroundFetch(ctx context.Context, g Git, repo RepoInfo) error {
	target, err := resolveRemote(ctx, g, repo)
	if err != nil {
		return nil
	}
	return boundedFetch(ctx, g, repo.Path, target)
}

func boundedFetch(ctx context.Context, g Git, path string, target remoteTarget) error {
	return boundRemoteCall(ctx, fetchTimeout, "fetch from "+Sanitize(target.name), func(ctx context.Context) error {
		return g.FetchRemote(ctx, path, target.name)
	})
}

func boundedDefaultBranchQuery(ctx context.Context, g Git, path string) (branch string, err error) {
	err = boundRemoteCall(ctx, queryTimeout, "default branch query to origin", func(ctx context.Context) error {
		branch, err = g.GetRemoteDefaultBranch(ctx, path)
		return err
	})
	return branch, err
}
