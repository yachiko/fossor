package git

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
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

// RemoteConfig is the part of a repository's configuration that decides which
// remote a bare `git fetch` contacts.
type RemoteConfig struct {
	// Remotes names every configured remote.
	Remotes []string
	// BranchRemotes holds branch.<name>.remote by branch.
	BranchRemotes map[string]string
}

// parseRemoteConfig reads `git config --null --get-regexp` output for the keys
// remote.<name>.<key> and branch.<name>.remote.
func parseRemoteConfig(out string) RemoteConfig {
	config := RemoteConfig{BranchRemotes: make(map[string]string)}
	for entry := range strings.SplitSeq(out, "\x00") {
		key, value, _ := strings.Cut(entry, "\n")
		section, rest, _ := strings.Cut(key, ".")
		i := strings.LastIndex(rest, ".")
		if i < 0 {
			continue
		}
		name := rest[:i]
		if section == "branch" {
			config.BranchRemotes[name] = value // as in Git, the last one wins
		} else if !slices.Contains(config.Remotes, name) {
			config.Remotes = append(config.Remotes, name)
		}
	}
	return config
}

// fetchRemote names the remote that a bare `git fetch` contacts with branch checked
// out, which is "(detached)" or empty if there is none. Observed with Git 2.98:
//
//	checkout                                     contacts
//	upstream on a remote                         that remote
//	branch.<name>.remote set, no tracking ref    that remote, which may be a URL
//	upstream is a local branch                   ".", the repository itself
//	no upstream, or detached HEAD, and
//	  origin among several remotes               origin
//	  exactly one remote, whatever its name      that remote
//	  several remotes, none called origin        nothing
//	  no remotes                                 nothing
//
// All rows but the last four are branch.<name>.remote. remote.pushDefault,
// checkout.defaultRemote and branch.<name>.pushRemote have no influence. In the
// "nothing" rows this returns origin, which then turns out not to exist. A remote
// counts even if only remote.<name>.prune or the like is set, in any config file.
func (c RemoteConfig) fetchRemote(branch string) string {
	if remote, ok := c.BranchRemotes[branch]; ok {
		return remote // empty disables the fallbacks below and names no remote
	}
	if len(c.Remotes) == 1 {
		return c.Remotes[0]
	}
	return "origin"
}

// checkout is a repository together with the remote that background work on it
// contacts.
type checkout struct {
	repo   RepoInfo
	remote string
	// guessed means that remote comes from RepoInfo.fetchRemote. Only a guess whose
	// remote turns out not to exist is worth a look at the configuration.
	guessed bool
}

// newCheckout spends a Git process only on a repository without an upstream,
// where the status output does not tell the remote.
func newCheckout(ctx context.Context, g Git, configs *remoteConfigs, repo RepoInfo) checkout {
	c := checkout{repo: repo, remote: repo.fetchRemote(), guessed: true}
	if repo.Upstream == "" {
		c = c.resolve(configs.load(ctx, g, repo))
	}
	return c
}

// resolve replaces a guess by the remote that config determines. Without a
// readable config the guess stands, and the remote call reports any problem.
func (c checkout) resolve(config *RemoteConfig) checkout {
	if c.guessed && config != nil {
		c.remote = config.fetchRemote(c.repo.Branch)
	}
	c.guessed = false
	return c
}

// remoteConfigs reads each repository's RemoteConfig at most once per scan, as its
// worktrees share it. It is safe for concurrent use.
type remoteConfigs struct {
	mu    sync.Mutex
	loads map[string]func() *RemoteConfig // by coordinator key
}

func newRemoteConfigs() *remoteConfigs {
	return &remoteConfigs{loads: make(map[string]func() *RemoteConfig)}
}

// load returns nil if the configuration cannot be read.
func (r *remoteConfigs) load(ctx context.Context, g Git, repo RepoInfo) *RemoteConfig {
	r.mu.Lock()
	load := r.loads[repo.CoordinatorKey()]
	if load == nil {
		load = sync.OnceValue(func() *RemoteConfig {
			config, err := g.RemoteConfig(ctx, repo.Path)
			if err != nil {
				return nil
			}
			return &config
		})
		r.loads[repo.CoordinatorKey()] = load
	}
	r.mu.Unlock()
	return load()
}

// remoteTarget is an existing remote that background work may contact.
type remoteTarget struct {
	name string
	host string // empty for a local remote or if unknown
	// url means that name is a URL or path given in place of a remote. It may
	// contain credentials, so it must not be shown or stored.
	url bool
}

func (t remoteTarget) label() string {
	if !t.url {
		return Sanitize(t.name)
	}
	if t.host == "" {
		return "a local path"
	}
	return Sanitize(t.host)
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
		if strings.ContainsAny(name, `/:\`) {
			return remoteTarget{name: name, host: remoteHost(name), url: true}, nil
		}
		return target, err
	}
	if err == nil {
		target.host = remoteHost(url)
	}
	return target, nil
}

// BackgroundFetch fetches on behalf of auto-refresh what a bare `git fetch` in repo
// would, bounded by backgroundFetchTimeout. Without a remote it does nothing.
func BackgroundFetch(ctx context.Context, g Git, repo RepoInfo) error {
	configs := newRemoteConfigs()
	c := newCheckout(ctx, g, configs, repo)
	target, err := lookUpRemote(ctx, g, repo.Path, c.remote)
	if err != nil && c.guessed {
		c = c.resolve(configs.load(ctx, g, repo))
		target, err = lookUpRemote(ctx, g, repo.Path, c.remote)
	}
	if err != nil {
		return nil
	}
	return boundedFetch(ctx, g, repo.Path, target)
}

func boundedFetch(ctx context.Context, g Git, path string, target remoteTarget) error {
	return boundRemoteCall(ctx, fetchTimeout, "fetch from "+target.label(), func(ctx context.Context) error {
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
