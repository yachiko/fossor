package git

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func noRemotes(_, remote string) (string, error) {
	return "", fmt.Errorf("%w: %s", ErrNoSuchRemote, remote)
}

func TestDiscoverCompletesRepositoriesWithoutRemote(t *testing.T) {
	root := t.TempDir()
	paths := append(makeCheckouts(t, root, "single", 3), makeCheckouts(t, root, "family", 5)...)
	broken := makeCheckouts(t, root, "broken", 1)[0]
	g := newFamilyTestGit(root)
	g.remoteURL = noRemotes
	g.statusErr = map[string]error{broken: errors.New("broken index")}

	terminals := discoverCached(t, root, g, nil)

	if len(g.fetched) != 0 || g.remoteDefaultCalls != 0 {
		t.Errorf("fetches = %v, default branch queries = %d; want none", g.fetched, g.remoteDefaultCalls)
	}
	for _, path := range append(paths, broken) {
		got, ok := terminals[path]
		if !ok || got.Skipped || got.FetchErr != nil || got.Repo.Path != path || got.Revision == 0 {
			t.Errorf("%s: result = %#v (present %v), want success", path, got, ok)
		}
		if !got.Repo.LastFetchedAt.IsZero() || got.Repo.LastFetchedRemote != "" {
			t.Errorf("%s: record = %v %q, want none", path, got.Repo.LastFetchedAt, got.Repo.LastFetchedRemote)
		}
	}
	// Nothing was fetched, so only the failed first read is repeated.
	if len(g.refreshed) != 1 || g.refreshed[broken] != 1 {
		t.Errorf("status rereads = %v, want only %s", g.refreshed, broken)
	}
}

func TestDiscoverWithoutOriginSkipsOnlyDefaultBranchQuery(t *testing.T) {
	root := t.TempDir()
	path := makeCheckouts(t, root, "single", 1)[0]
	g := newFamilyTestGit(root)
	g.upstreams = map[string]string{path: "fork/main"}
	g.remoteURL = func(path, remote string) (string, error) {
		if remote == "origin" {
			return noRemotes(path, remote)
		}
		return "https://fork.example/repo", nil
	}
	got := discoverCached(t, root, g, nil)[path]
	if len(g.fetched) != 1 || g.fetchedRemotes[0] != "fork" || g.remoteDefaultCalls != 0 {
		t.Errorf("fetched %v from %v, default branch queries = %d; want fork once and no query", g.fetched, g.fetchedRemotes, g.remoteDefaultCalls)
	}
	if got.FetchErr != nil || got.Repo.LastFetchedRemote != "fork" {
		t.Errorf("result = %#v, want a recorded fetch of fork", got)
	}
}

func TestDiscoverRepositoryWithoutRemotesRealGit(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "repo")
	runGitCmd(t, root, "init", path)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	got, ok := collectTerminals(t, Discover(ctx, DiscoveryOptions{
		RootDir: root, Git: NewExecGit(), Fetch: true, Coordinator: NewOperationCoordinator(),
	}), nil)[path]
	if !ok || got.FetchErr != nil || got.Repo.Error != nil || !got.Repo.LastFetchedAt.IsZero() {
		t.Errorf("result = %#v (present %v), want success without a fetch record", got, ok)
	}
}
