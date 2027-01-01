package mainscreen

import (
	"context"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/yachiko/fossor/internal/git"
)

// SortColumn identifies which column to sort by.
type SortColumn int

const (
	SortName SortColumn = iota
	SortBranch
	SortAhead
	SortBehind
	SortChanges
	SortStatus
)

// FilterMode controls which repos are visible.
type FilterMode int

const (
	FilterAll        FilterMode = iota
	FilterError                 // Only repos with StatusError
	FilterNonDefault            // Only repos with StatusNonDefault
	FilterDiverged              // Only repos with StatusDiverged
	FilterBehind                // Only repos with StatusBehind
	FilterAhead                 // Only repos with StatusAhead
	FilterDirty                 // Only repos with StatusDirty
	FilterUpToDate              // Only repos with StatusUpToDate
	filterModeCount             // sentinel for cycling
)

var filterModeNames = [filterModeCount]string{"All", "Error", "Non-default", "Diverged", "Behind", "Ahead", "Dirty", "Up to date"}

func (f FilterMode) String() string {
	if int(f) < len(filterModeNames) {
		return filterModeNames[f]
	}
	return "All"
}

// VerificationState says how much of a row this scan has confirmed. It is UI
// metadata, deliberately separate from git.RepoStatus.
type VerificationState int

const (
	// Unverified rows come from the discovery cache and have not been read yet:
	// nothing they show can be relied on.
	Unverified VerificationState = iota
	// Verified rows have fresh local status and no failed or pending fetch.
	Verified
	// RemoteError rows have fresh local status, but their latest fetch or pull
	// failed, so the remote-tracking refs and ahead/behind may be outdated.
	RemoteError
	// Checking rows have fresh local status while their remote refresh runs;
	// only ahead/behind may still change.
	Checking
)

// Actionable reports whether this scan has read the row's local state. That is
// all it takes to switch branches, to use the manage view without restrictions
// and to be included in a bulk pull or fetch, so only Unverified rows are
// excluded. The remote does not matter: local work does not need it, and remote
// operations contact it themselves, which is also how a RemoteError is resolved.
func (s VerificationState) Actionable() bool {
	return s != Unverified
}

// Model is the main screen model.
type Model struct {
	Repos        []git.RepoInfo
	index        map[string]int // positions in Repos by path
	Git          git.Git
	Coordinator  *git.OperationCoordinator
	RootDir      string
	OpenCmd      string
	cursor       int
	scrollOffset int
	sortCol      SortColumn
	sortAsc      bool
	searching    bool
	searchText   textinput.Model
	filtered     []int      // indices into Repos
	rows         []tableRow // cached visibleRows; nil after a change to the table
	filterMode   FilterMode
	width        int
	height       int
	statusMsg    string // transient message; hides progressMsg while set
	statusSeq    uint64 // sequence number of statusMsg
	progressMsg  string // running discovery work, shown with the spinner
	spinner      string // current rendered spinner frame
	batch        batch
	verification map[string]VerificationState
	remoteErrors map[string]string // reasons of RemoteError rows; written with verification
	collapsed    map[string]bool
	ctx          context.Context
	bulkBatch    uint64 // identity of the latest bulk operation
}

type tableRow struct {
	repoIndex int
	groupKey  string
	groupName string
	groupSize int
	groupRoot bool
}

// rowID identifies a table row across rebuilds: checkouts by path, root-less
// worktree headers by group key.
type rowID struct {
	path  string
	group string
}

// selection pins the cursor to a row identity while rows are re-sorted or
// re-filtered underneath it.
type selection struct {
	id     rowID
	offset int // cursor position within the viewport
	ok     bool
}

// New creates a new main screen model.
func New(g git.Git, rootDir, openCmd string, coordinators ...*git.OperationCoordinator) Model {
	ti := textinput.New()
	ti.Placeholder = "Search repos..."
	ti.CharLimit = 100

	m := Model{
		Git:          g,
		RootDir:      rootDir,
		OpenCmd:      openCmd,
		sortCol:      SortName,
		sortAsc:      true,
		searchText:   ti,
		index:        make(map[string]int),
		verification: make(map[string]VerificationState),
		remoteErrors: make(map[string]string),
		collapsed:    make(map[string]bool),
		ctx:          context.Background(),
	}
	if len(coordinators) > 0 {
		m.Coordinator = coordinators[0]
	}
	return m
}

// SetContext binds background operations to the application lifetime.
func (m *Model) SetContext(ctx context.Context) { m.ctx = ctx }

func (m *Model) operationContext() context.Context {
	if m.ctx == nil {
		return context.Background()
	}
	return m.ctx
}

func (m *Model) Init() tea.Cmd {
	return nil
}

func (m *Model) SetSize(w, h int) {
	m.width = w
	m.height = h

	// Scroll a long search text within what the indent, prompt, cursor and the
	// longest filter label leave, instead of cutting off its end.
	m.searchText.Width = max(1, w-len("  > ")-1-len(" [Non-default]"))
	m.searchText.SetCursor(m.searchText.Position())

	// Keep the cursor visible, and use new lines for rows that were above.
	m.scrollOffset = min(m.scrollOffset, len(m.visibleRows())-m.TableHeight())
	m.clampScroll()
}

// SetStatus shows a transient message, without a spinner, on top of any
// progress. seq identifies the message to ClearStatus.
func (m *Model) SetStatus(msg string, seq uint64) {
	m.statusMsg = msg
	m.statusSeq = seq
}

// ClearStatus removes the transient message shown with seq and uncovers the
// progress. It does nothing if another message has replaced it.
func (m *Model) ClearStatus(seq uint64) {
	if seq == m.statusSeq {
		m.statusMsg = ""
	}
}

// SetProgress sets the progress text shown with the spinner whenever there is
// no transient message. An empty msg ends the progress.
func (m *Model) SetProgress(msg string) {
	m.progressMsg = msg
}

// SetSpinner stores the rendered spinner frame shown by progress messages.
func (m *Model) SetSpinner(frame string) {
	m.spinner = frame
}

// clampScroll adjusts scrollOffset so the cursor is always visible.
func (m *Model) clampScroll() {
	th := m.TableHeight()
	if m.cursor < m.scrollOffset {
		m.scrollOffset = m.cursor
	}
	if m.cursor >= m.scrollOffset+th {
		m.scrollOffset = m.cursor - th + 1
	}
	if m.scrollOffset < 0 {
		m.scrollOffset = 0
	}
}

// UpdateRepo updates or inserts a repo in the list.
func (m *Model) UpdateRepo(repo git.RepoInfo) {
	old, known := m.Repo(repo.Path), m.HasRepo(repo.Path)
	regroups := !known || old.CoordinatorKey() != repo.CoordinatorKey() || old.LinkedWorktree != repo.LinkedWorktree
	m.change(repo.Path, regroups, []string{old.CoordinatorKey(), repo.CoordinatorKey()}, func() {
		if !known {
			i := len(m.Repos)
			m.index[repo.Path] = i
			m.Repos = append(m.Repos, repo)
			m.batch.moveToEnd(i)
			return
		}
		i := m.index[repo.Path] // change may have moved the row
		m.Repos[i] = repo
		switch order := m.compareKeys(m.sortKey(old), m.sortKey(repo)); {
		case order < 0:
			m.batch.moveToFront(i)
		case order > 0:
			m.batch.moveToEnd(i)
		}
	})
}

// Repo returns the row with the given path, or a zero RepoInfo if there is none.
func (m *Model) Repo(path string) git.RepoInfo {
	if i, ok := m.index[path]; ok {
		return m.Repos[i]
	}
	return git.RepoInfo{}
}

// HasRepo reports whether the list contains a repo with the given path.
func (m *Model) HasRepo(path string) bool {
	_, ok := m.index[path]
	return ok
}

// reindex must run whenever rows have moved within Repos.
func (m *Model) reindex() {
	clear(m.index)
	for i := range m.Repos {
		m.index[m.Repos[i].Path] = i
	}
}

// AddCachedRepo hydrates a persisted row without treating it as live state.
func (m *Model) AddCachedRepo(repo git.RepoInfo) {
	m.UpdateRepo(repo)
	m.recordVerification(repo.Path, Unverified, "")
}

// SetVerification sets the state of the row at path. Use SetRemoteError for a
// RemoteError whose reason is known.
func (m *Model) SetVerification(path string, state VerificationState) {
	m.setVerification(path, state, "")
}

// SetRemoteError marks the row at path as RemoteError because of reason, which
// is shown while the row is selected.
func (m *Model) SetRemoteError(path, reason string) {
	m.setVerification(path, RemoteError, reason)
}

// RemoteErrorReason returns why the row at path is in RemoteError, or "" if it
// is not or the reason is unknown.
func (m *Model) RemoteErrorReason(path string) string {
	return m.remoteErrors[path]
}

// recordVerification is the only place that writes a row's state and reason, so
// that a reason exists only for the RemoteError it explains.
func (m *Model) recordVerification(path string, state VerificationState, reason string) {
	m.verification[path] = state
	if state == RemoteError && reason != "" {
		m.remoteErrors[path] = reason
	} else {
		delete(m.remoteErrors, path)
	}
}

func (m *Model) setVerification(path string, state VerificationState, reason string) {
	previous, known := m.verification[path]
	// Filter membership depends on verification; unfiltered rows are unaffected.
	if known && previous == state || !m.filtering() {
		m.recordVerification(path, state, reason)
		return
	}
	m.change(path, false, []string{m.Repo(path).CoordinatorKey()}, func() {
		m.recordVerification(path, state, reason)
	})
}

// Prune removes rows and verification metadata absent from a completed scan.
func (m *Model) Prune(paths map[string]bool) {
	m.Batch(func() {
		m.flush()
		kept := m.Repos[:0]
		for _, repo := range m.Repos {
			if paths[repo.Path] {
				kept = append(kept, repo)
			} else {
				delete(m.verification, repo.Path)
				delete(m.remoteErrors, repo.Path)
			}
		}
		m.Repos = kept
		m.reindex()
		m.batch.dirty = true
		m.flush()
	})
}

func (m *Model) Verification(path string) VerificationState {
	if state, ok := m.verification[path]; ok {
		return state
	}
	return Verified
}

func (m *Model) IsActionable(repo git.RepoInfo) bool {
	return m.Verification(repo.Path).Actionable()
}

// SelectedRepo returns the currently selected repo, if any.
func (m *Model) SelectedRepo() (git.RepoInfo, bool) {
	rows := m.visibleRows()
	if len(rows) == 0 || m.cursor >= len(rows) || rows[m.cursor].repoIndex < 0 {
		return git.RepoInfo{}, false
	}
	return m.Repos[rows[m.cursor].repoIndex], true
}

// visibleIndices returns actionable checkout rows, never group headers.
func (m *Model) visibleIndices() []int {
	rows := m.visibleRows()
	indices := make([]int, 0, len(rows))
	for _, row := range rows {
		if row.repoIndex >= 0 {
			indices = append(indices, row.repoIndex)
		}
	}
	return indices
}

// visibleRows returns the table as it was last rebuilt. Callers must not modify
// the result: it is shared until the table changes.
func (m *Model) visibleRows() []tableRow {
	if m.rows == nil {
		m.rows = m.buildRows()
	}
	return m.rows
}

func (m *Model) buildRows() []tableRow {
	var indices []int
	if m.filtered != nil {
		indices = m.filtered
	} else {
		indices = make([]int, len(m.Repos))
		for i := range indices {
			indices[i] = i
		}
	}
	groups := make(map[string][]int)
	var order []string
	for _, i := range indices {
		key := m.Repos[i].CoordinatorKey()
		if _, ok := groups[key]; !ok {
			order = append(order, key)
		}
		groups[key] = append(groups[key], i)
	}
	rows := make([]tableRow, 0, len(indices))
	for _, key := range order {
		members := groups[key]
		if len(members) < 2 {
			rows = append(rows, tableRow{repoIndex: members[0]})
			continue
		}
		primary := -1
		groupName := m.Repos[members[0]].Name
		for _, i := range members {
			if !m.Repos[i].LinkedWorktree {
				groupName = m.Repos[i].Name
				primary = i
				break
			}
		}
		if primary >= 0 {
			rows = append(rows, tableRow{repoIndex: primary, groupKey: key, groupSize: len(members), groupRoot: true})
		} else {
			rows = append(rows, tableRow{repoIndex: -1, groupKey: key, groupName: groupName, groupSize: len(members)})
		}
		if !m.collapsed[key] {
			for _, i := range members {
				if i == primary {
					continue
				}
				rows = append(rows, tableRow{repoIndex: i, groupKey: key})
			}
		}
	}
	return rows
}

func (m *Model) rowID(row tableRow) rowID {
	if row.repoIndex < 0 {
		return rowID{group: row.groupKey}
	}
	return rowID{path: m.Repos[row.repoIndex].Path}
}

// captureSelection must run before Repos, filtered or collapsed change, while
// visibleRows still describes what the user is looking at.
func (m *Model) captureSelection() selection {
	rows := m.visibleRows()
	if m.cursor < 0 || m.cursor >= len(rows) {
		return selection{}
	}
	return selection{id: m.rowID(rows[m.cursor]), offset: m.cursor - m.scrollOffset, ok: true}
}

// restoreSelection moves the cursor back onto the captured row, keeping its
// screen line where possible; a vanished row falls back to index clamping.
func (m *Model) restoreSelection(sel selection) {
	if sel.ok {
		rows := m.visibleRows()
		for i, row := range rows {
			if m.rowID(row) != sel.id {
				continue
			}
			m.cursor = i
			m.scrollOffset = min(i-sel.offset, len(rows)-m.TableHeight())
			m.clampScroll()
			return
		}
	}
	m.clampCursor()
}

// refilter rebuilds rows after a sort, search or filter change.
func (m *Model) refilter() {
	m.rebuild(m.captureSelection())
}

// rebuild re-sorts and re-filters Repos, then restores sel.
func (m *Model) rebuild(sel selection) {
	m.rows = nil
	m.sortRepos()
	defer m.restoreSelection(sel)

	if !m.filtering() {
		m.filtered = nil
		return
	}

	query := strings.ToLower(m.searchText.Value())
	m.filtered = []int{}
	for i, r := range m.Repos {
		if m.matches(r, query) {
			m.filtered = append(m.filtered, i)
		}
	}
}

// filtering reports whether a filter or search may hide rows.
func (m *Model) filtering() bool {
	return m.filterMode != FilterAll || m.searchText.Value() != ""
}

// matches reports whether r passes the filter and the lower-case search query.
func (m *Model) matches(r git.RepoInfo, query string) bool {
	if !m.matchesFilter(r) {
		return false
	}
	return query == "" ||
		strings.Contains(strings.ToLower(r.Name), query) ||
		strings.Contains(strings.ToLower(r.Path), query) ||
		strings.Contains(strings.ToLower(r.CommonGitDir), query) ||
		strings.Contains(strings.ToLower(r.Branch), query) ||
		strings.Contains(strings.ToLower(r.DefaultBranch), query) ||
		strings.Contains(strings.ToLower(r.Remote), query) ||
		strings.Contains(strings.ToLower(r.Status.String()), query)
}

func (m *Model) matchesFilter(r git.RepoInfo) bool {
	verification := m.Verification(r.Path)
	if verification == Unverified {
		return false
	}
	if verification == RemoteError {
		return m.filterMode == FilterAll || m.filterMode == FilterError
	}
	switch m.filterMode {
	case FilterError:
		return r.Status == git.StatusError
	case FilterNonDefault:
		return r.Status == git.StatusNonDefault
	case FilterDiverged:
		return r.Status == git.StatusDiverged
	case FilterBehind:
		return r.Status == git.StatusBehind
	case FilterAhead:
		return r.Status == git.StatusAhead
	case FilterDirty:
		return r.Status == git.StatusDirty
	case FilterUpToDate:
		return r.Status == git.StatusUpToDate
	default:
		return true
	}
}

// cycleFilter advances to the next filter mode that has repos, or back to All.
func (m *Model) cycleFilter() {
	counts := make(map[git.RepoStatus]int)
	for _, r := range m.Repos {
		verification := m.Verification(r.Path)
		if verification == Unverified {
			continue
		}
		if verification == RemoteError {
			counts[git.StatusError]++
			continue
		}
		counts[r.Status]++
	}

	// Cycle order: status filters that have repos, then All.
	type entry struct {
		mode   FilterMode
		status git.RepoStatus
	}
	statusOrder := []entry{
		{FilterError, git.StatusError},
		{FilterNonDefault, git.StatusNonDefault},
		{FilterDiverged, git.StatusDiverged},
		{FilterBehind, git.StatusBehind},
		{FilterAhead, git.StatusAhead},
		{FilterDirty, git.StatusDirty},
		{FilterUpToDate, git.StatusUpToDate},
	}

	// Build the active cycle: non-empty statuses + All at the end
	var cycle []FilterMode
	for _, e := range statusOrder {
		if counts[e.status] > 0 {
			cycle = append(cycle, e.mode)
		}
	}
	cycle = append(cycle, FilterAll)

	// Find current position and advance to next
	for i, fm := range cycle {
		if fm == m.filterMode {
			m.filterMode = cycle[(i+1)%len(cycle)]
			return
		}
	}
	m.filterMode = FilterAll
}

func (m *Model) clampCursor() {
	vis := m.visibleRows()
	if m.cursor < 0 {
		m.cursor = 0
	}
	if len(vis) > 0 && m.cursor >= len(vis) {
		m.cursor = len(vis) - 1
	}
	m.clampScroll()
}
