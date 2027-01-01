package mainscreen

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/yachiko/fossor/internal/git"
)

// checkIndex compares every lookup by path with a linear scan of the rows.
func checkIndex(t *testing.T, m *Model, paths []string) {
	t.Helper()
	if len(m.index) != len(m.Repos) {
		t.Fatalf("index has %d entries for %d rows", len(m.index), len(m.Repos))
	}
	for _, path := range paths {
		i := slices.IndexFunc(m.Repos, func(r git.RepoInfo) bool { return r.Path == path })
		want := git.RepoInfo{}
		if i >= 0 {
			want = m.Repos[i]
		}
		if got := m.Repo(path); got != want || m.HasRepo(path) != (i >= 0) {
			t.Fatalf("lookup of %s = %+v (known %v), want %+v at %d", path, got, m.HasRepo(path), want, i)
		}
	}
}

func testPaths(n int) []string {
	paths := make([]string, n)
	for i := range paths {
		paths[i] = fmt.Sprintf("/repos/%02d", i)
	}
	return paths
}

// randomRepo returns a row for path with few distinct values, so that sorting
// has many ties. Some rows belong to worktree families.
func randomRepo(rng *rand.Rand, path string) git.RepoInfo {
	repo := git.RepoInfo{
		Path: path, Name: fmt.Sprintf("n%d", rng.IntN(6)), Branch: fmt.Sprintf("b%d", rng.IntN(3)),
		Ahead: rng.IntN(3), Behind: rng.IntN(3), Changes: rng.IntN(3),
		Status: git.RepoStatus(1 + rng.IntN(int(git.StatusError))),
	}
	if family := rng.IntN(8); family < 2 {
		repo.CommonGitDir = fmt.Sprintf("/family/%d", family)
		repo.LinkedWorktree = rng.IntN(5) > 0
	}
	return repo
}

func TestIndexMatchesLinearScan(t *testing.T) {
	const seed = 42
	rng := rand.New(rand.NewPCG(seed, 0))
	t.Logf("seed %d", seed)
	m := New(nil, "", "")
	m.SetSize(120, 20)
	paths := testPaths(40)
	checkIndex(t, &m, paths)
	for range 3000 {
		path := paths[rng.IntN(len(paths))]
		switch rng.IntN(12) {
		case 0:
			m.toggleSort(SortColumn(rng.IntN(int(SortStatus) + 1)))
		case 1:
			m.filterMode = FilterMode(rng.IntN(int(filterModeCount)))
			m.refilter()
		case 2:
			keep := make(map[string]bool)
			for _, p := range paths {
				keep[p] = rng.IntN(10) > 0
			}
			m.Prune(keep)
		case 3:
			m.AddCachedRepo(randomRepo(rng, path))
		case 4:
			m.SetVerification(path, VerificationState(rng.IntN(4)))
		default:
			m.UpdateRepo(randomRepo(rng, path))
		}
		checkIndex(t, &m, paths)
	}
}
