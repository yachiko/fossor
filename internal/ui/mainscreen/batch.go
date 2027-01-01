package mainscreen

import (
	"cmp"
	"slices"
	"strings"

	"github.com/yachiko/fossor/internal/git"
)

// batch collects row changes so that sorting, filtering and restoring the
// selection happen once for all of them. The result is the same as if the table
// had been rebuilt after every change.
type batch struct {
	active bool
	dirty  bool      // rows changed since the last rebuild
	sel    selection // selected row as of the last rebuild
	// ranks orders rows with equal sort keys, by position in Repos. A row without
	// a rank keeps its position. Rebuilding after every change puts a changed row
	// before its new equals if it came from above them, and after them otherwise;
	// ranks record that, as Repos itself is not reordered within a batch.
	ranks map[int]int64
	moves int64
}

// rankEnd is greater than any position in Repos.
const rankEnd = 1 << 40

func (b *batch) moveToFront(i int) { b.move(i, -1, 0) }
func (b *batch) moveToEnd(i int)   { b.move(i, 1, rankEnd) }

func (b *batch) move(i int, direction, base int64) {
	if b.ranks == nil {
		b.ranks = make(map[int]int64)
	}
	b.moves++
	b.ranks[i] = base + direction*b.moves
}

// Batch runs apply and rebuilds the table once for all row changes it makes.
// Lookups by path see each change immediately; the visible rows, their order
// and the selection follow when Batch returns. apply must not change the
// sorting, filter, search or cursor.
func (m *Model) Batch(apply func()) {
	if m.batch.active {
		apply()
		return
	}
	m.batch.active, m.batch.sel = true, m.captureSelection()
	apply()
	m.flush()
	m.batch.active = false
}

// flush rebuilds the table if rows have changed since the last rebuild.
func (m *Model) flush() {
	if !m.batch.dirty {
		return
	}
	m.batch.dirty = false
	m.rebuild(m.batch.sel)
	m.batch.sel = m.captureSelection()
}

// change applies one change to the row at path. regroups tells whether it
// affects worktree groups, and groups names the groups the row was or is in.
//
// The selection falls back to a neighbour when its row disappears, and which one
// that is depends on the table at that moment. Changes that can do this, or that
// can select the first visible row, are therefore not deferred.
func (m *Model) change(path string, regroups bool, groups []string, apply func()) {
	m.Batch(func() {
		immediate := m.mayDeselect(path, regroups, groups)
		if immediate {
			m.flush()
		}
		apply()
		m.batch.dirty = true
		if immediate || !m.batch.sel.ok && m.matches(m.Repo(path), strings.ToLower(m.searchText.Value())) {
			m.flush()
		}
	})
}

// mayDeselect reports whether a change to the row at path can hide the selected
// row. Besides its own changes, only group membership can: a group header needs
// at least two members, and a collapsed group shows only one row.
func (m *Model) mayDeselect(path string, regroups bool, groups []string) bool {
	sel := m.batch.sel
	if !sel.ok {
		return false
	}
	if sel.id.path == path {
		return true
	}
	group := sel.id.group
	if group == "" {
		group = m.Repo(sel.id.path).CoordinatorKey()
		if !m.collapsed[group] {
			return false
		}
	}
	return (regroups || m.filtering()) && slices.Contains(groups, group)
}

// sortKey is the value of a row in the sorted column: text or a number.
type sortKey struct {
	text   string
	number int
}

func (m *Model) sortKey(r git.RepoInfo) sortKey {
	switch m.sortCol {
	case SortName:
		return sortKey{text: strings.ToLower(r.Name)}
	case SortBranch:
		return sortKey{text: strings.ToLower(r.Branch)}
	case SortAhead:
		return sortKey{number: r.Ahead}
	case SortBehind:
		return sortKey{number: r.Behind}
	case SortChanges:
		return sortKey{number: r.Changes}
	case SortStatus:
		return sortKey{number: int(r.Status)}
	}
	return sortKey{}
}

// compareKeys orders keys in the current sort direction.
func (m *Model) compareKeys(a, b sortKey) int {
	order := cmp.Or(strings.Compare(a.text, b.text), cmp.Compare(a.number, b.number))
	if !m.sortAsc {
		return -order
	}
	return order
}

// sortRepos sorts Repos and keeps the index in step. Rows with equal keys keep their order,
// except for those ranked by the current batch.
func (m *Model) sortRepos() {
	type entry struct {
		key  sortKey
		rank int64
		row  int
	}
	entries := make([]entry, len(m.Repos))
	for i, repo := range m.Repos {
		rank, ranked := m.batch.ranks[i]
		if !ranked {
			rank = int64(i)
		}
		entries[i] = entry{key: m.sortKey(repo), rank: rank, row: i}
	}
	clear(m.batch.ranks)
	m.batch.moves = 0

	order := func(a, b entry) int {
		return cmp.Or(m.compareKeys(a.key, b.key), cmp.Compare(a.rank, b.rank))
	}
	if !slices.IsSortedFunc(entries, order) {
		slices.SortFunc(entries, order)
		sorted := make([]git.RepoInfo, len(entries))
		for i, e := range entries {
			sorted[i] = m.Repos[e.row]
		}
		m.Repos = sorted
		m.reindex()
	}
}
