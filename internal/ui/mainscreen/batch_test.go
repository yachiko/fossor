package mainscreen

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"testing"

	"github.com/yachiko/fossor/internal/git"
)

// rebuildEach applies updates with a full rebuild after every single one, which
// is what a batch must be indistinguishable from.
type rebuildEach struct{ Model }

func (r *rebuildEach) update(repo git.RepoInfo) {
	sel := r.captureSelection()
	found := false
	for i := range r.Repos {
		if r.Repos[i].Path == repo.Path {
			r.Repos[i], found = repo, true
		}
	}
	if !found {
		r.Repos = append(r.Repos, repo)
	}
	r.reindex()
	r.rebuild(sel)
}

func (r *rebuildEach) verify(path string, state VerificationState) {
	previous, known := r.verification[path]
	r.verification[path] = state
	if (!known || previous != state) && r.filtering() {
		r.refilter()
	}
}

func assertSameTable(t *testing.T, got, want *Model) {
	t.Helper()
	for i := range max(len(got.Repos), len(want.Repos)) {
		if i >= len(got.Repos) || i >= len(want.Repos) || got.Repos[i] != want.Repos[i] {
			t.Fatalf("row %d differs:\n got %+v\nwant %+v", i, got.Repos, want.Repos)
		}
	}
	if !reflect.DeepEqual(got.verification, want.verification) {
		t.Fatalf("verification = %v, want %v", got.verification, want.verification)
	}
	if !reflect.DeepEqual(got.visibleRows(), want.visibleRows()) {
		t.Fatalf("visible rows = %+v, want %+v", got.visibleRows(), want.visibleRows())
	}
	if got.cursor != want.cursor {
		t.Fatalf("cursor = %d, want %d", got.cursor, want.cursor)
	}
}

func TestBatchEqualsRebuildAfterEachUpdate(t *testing.T) {
	for seed := range uint64(40) {
		t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) {
			rng := rand.New(rand.NewPCG(seed, 0))
			batched := New(nil, "", "")
			single := rebuildEach{New(nil, "", "")}
			both := []*Model{&batched, &single.Model}
			for _, m := range both {
				m.SetSize(120, 20)
			}
			paths := testPaths(25)
			for range 60 {
				// What a user can do between two batches.
				action, arg, steps := rng.IntN(8), rng.IntN(100), rng.IntN(30)
				for _, m := range both {
					switch action {
					case 0, 1:
						m.toggleSort(SortColumn(arg % int(SortStatus+1)))
					case 2:
						m.filterMode = FilterMode(arg % int(filterModeCount))
						m.refilter()
					case 3:
						m.searchText.SetValue([]string{"", "n1", "b2", "nothing"}[arg%4])
						m.refilter()
					case 4:
						m.toggleSelectedGroup()
					default:
						m.cursor = arg % (len(m.visibleRows()) + 1)
						m.clampCursor()
					}
				}
				batched.Batch(func() {
					for range steps {
						path := paths[rng.IntN(len(paths))]
						if rng.IntN(3) == 0 {
							state := VerificationState(rng.IntN(4))
							batched.SetVerification(path, state)
							single.verify(path, state)
							continue
						}
						repo := randomRepo(rng, path)
						batched.UpdateRepo(repo)
						single.update(repo)
						if got := batched.Repo(path); got != repo {
							t.Fatalf("lookup within the batch = %+v, want %+v", got, repo)
						}
					}
				})
				assertSameTable(t, &batched, &single.Model)
				checkIndex(t, &batched, paths)
			}
		})
	}
}

func TestPruneWithinBatch(t *testing.T) {
	m := New(nil, "", "")
	m.Batch(func() {
		for _, name := range []string{"c", "b", "a"} {
			m.UpdateRepo(git.RepoInfo{Name: name, Path: "/repos/" + name})
		}
		m.Prune(map[string]bool{"/repos/a": true, "/repos/c": true})
		m.UpdateRepo(git.RepoInfo{Name: "0", Path: "/repos/0"})
	})
	var got string
	for _, repo := range m.Repos {
		got += repo.Name
	}
	if got != "0ac" {
		t.Errorf("rows = %q, want 0ac", got)
	}
	if got := selectedPath(t, &m); got != "/repos/c" {
		t.Errorf("selected %s, want the first row that arrived", got)
	}
	checkIndex(t, &m, []string{"/repos/0", "/repos/a", "/repos/b", "/repos/c"})
}
