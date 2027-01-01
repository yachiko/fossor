package git

import (
	"context"
	"errors"
)

// remoteTarget is a remote that background work may contact.
type remoteTarget struct {
	name string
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
	if _, err := g.RemoteURL(ctx, path, name); errors.Is(err, ErrNoSuchRemote) {
		return target, err
	}
	return target, nil
}

// BackgroundFetch fetches the remote repo tracks on behalf of auto-refresh,
// bounded by BackgroundRemoteTimeout. Without that remote it does nothing.
func BackgroundFetch(ctx context.Context, g Git, repo RepoInfo) error {
	target, err := resolveRemote(ctx, g, repo)
	if err != nil {
		return nil
	}
	return boundedFetch(ctx, g, repo.Path, target)
}

func boundedFetch(ctx context.Context, g Git, path string, target remoteTarget) error {
	ctx, cancel := context.WithTimeout(ctx, BackgroundRemoteTimeout)
	defer cancel()
	return g.FetchRemote(ctx, path, target.name)
}
