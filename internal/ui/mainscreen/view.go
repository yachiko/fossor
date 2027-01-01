package mainscreen

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/yachiko/fossor/internal/git"
	"github.com/yachiko/fossor/internal/ui/common"
	"github.com/yachiko/fossor/internal/ui/components"
)

var (
	headerStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(common.ColorAccent)

	selectedStyle = lipgloss.NewStyle().
			Background(common.ColorSurface).
			Foreground(common.ColorWhite)
)

func (m *Model) hasWorktrees() bool {
	for _, repo := range m.Repos {
		if repo.LinkedWorktree {
			return true
		}
	}
	return false
}

func (m *Model) statusCountsView() string {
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

	// Display order: most urgent first
	order := []git.RepoStatus{
		git.StatusError,
		git.StatusNonDefault,
		git.StatusDiverged,
		git.StatusBehind,
		git.StatusAhead,
		git.StatusDirty,
		git.StatusUpToDate,
	}

	var parts []string
	for _, s := range order {
		label := strings.ToLower(s.String())
		style := lipgloss.NewStyle().Foreground(common.StatusColor(s.String()))
		parts = append(parts, style.Render(fmt.Sprintf("%d %s", counts[s], label)))
	}
	return strings.Join(parts, "  ")
}

// View renders exactly as many lines as the screen is high. No line is wider
// than the screen, and none wraps: a second line would push the rest down.
func (m *Model) View() string {
	if m.width <= 0 || m.height <= 0 {
		return ""
	}

	// Looks at every repo, so it is done once per frame rather than per row.
	worktrees := m.hasWorktrees()
	cols := layoutColumns(m.width, worktrees)

	lines := make([]string, 0, max(m.height, minHeight))
	header := m.headerView(cols)
	lines = append(lines, header[:]...)

	rows := m.visibleRows()
	tableHeight := m.TableHeight()
	start := min(m.scrollOffset, len(rows))
	end := min(start+tableHeight, len(rows))
	for vi := start; vi < end; vi++ {
		lines = append(lines, m.rowView(rows[vi], vi == m.cursor, cols))
	}
	for range tableHeight - (end - start) {
		lines = append(lines, "")
	}

	footer := m.footerView()
	lines = append(lines, footer[:]...)
	return strings.Join(lines[max(0, len(lines)-m.height):], "\n")
}

// headerView renders everything above the table rows.
func (m *Model) headerView(cols columns) [headerLines]string {
	// Title with status counts
	dirStyle := lipgloss.NewStyle().Foreground(common.ColorMuted)
	title := common.TitleStyle.Render("fossor") + "  " + dirStyle.Render(displayText(m.RootDir))
	if counts := m.statusCountsView(); counts != "" {
		gap := max(2, m.width-lipgloss.Width(title)-lipgloss.Width(counts))
		title += strings.Repeat(" ", gap) + counts
	}

	// Search + filter line (always reserved)
	search := "  "
	if m.searching || m.searchText.Value() != "" {
		search += m.searchText.View()
	}
	if m.filterMode != FilterAll {
		filter := lipgloss.NewStyle().Foreground(common.ColorYellow).Render("[" + m.filterMode.String() + "]")
		gap := max(1, m.width-lipgloss.Width(search)-lipgloss.Width(filter))
		search += strings.Repeat(" ", gap) + filter
	}

	// Column names
	label := func(name string, col SortColumn) string {
		if m.sortCol != col {
			return name
		}
		if m.sortAsc {
			return name + " ▲"
		}
		return name + " ▼"
	}
	names := cols.line("",
		label("Name", SortName),
		label("Branch", SortBranch),
		label("Ahead", SortAhead),
		label("Behind", SortBehind), // one cell too wide with an indicator; Status has room
		label("Changes", SortChanges),
	)
	if cols.status > 0 {
		names += label("Status", SortStatus)
	}
	names = m.clip(strings.TrimRight(names, " "))

	return [...]string{
		m.clip(title),
		m.clip(search),
		headerStyle.Width(m.width).Render(names),
		m.rule(),
	}
}

// rowView renders one table row.
func (m *Model) rowView(tableRow tableRow, selected bool, cols columns) string {
	if tableRow.repoIndex < 0 {
		marker := m.worktreeMarker(tableRow)
		row := fmt.Sprintf("  %-*s %s worktrees (%d)", colWorktree, marker, displayText(tableRow.groupName), tableRow.groupSize)
		style := lipgloss.NewStyle().Bold(true).Foreground(common.ColorAccent)
		if selected {
			style = selectedStyle.Bold(true)
		}
		return style.Width(m.width).Render(m.clip(row))
	}
	repo := m.Repos[tableRow.repoIndex]
	verification := m.Verification(repo.Path)

	aheadStr := "-"
	behindStr := "-"
	changesStr := "-"
	if repo.Status != 0 { // not unknown
		aheadStr = fmt.Sprintf("%d", repo.Ahead)
		behindStr = fmt.Sprintf("%d", repo.Behind)
		if repo.Changes > 0 {
			changesStr = fmt.Sprintf("%d", repo.Changes)
		}
	}

	statusStr := repo.Status.String()
	switch verification {
	case Unverified:
		statusStr = "stale"
	case RemoteError:
		statusStr = "remote error"
	}
	if repo.Status == 0 {
		statusStr = "..."
	}
	statusColor := common.StatusColor(statusStr)
	statusStr = truncate(statusStr, cols.status)

	name := displayText(repo.Name)
	if tableRow.groupKey != "" && !tableRow.groupRoot {
		name = "  " + name
	}
	marker := ""
	if tableRow.groupRoot {
		marker = m.worktreeMarker(tableRow)
	}
	rowNoStatus := cols.line(marker,
		truncate(name, cols.name),
		truncate(displayText(repo.Branch), cols.branch),
		truncate(aheadStr, cols.ahead),
		truncate(behindStr, cols.behind),
		truncate(changesStr, cols.changes),
	)
	if cols.name == 0 { // not even the indent may fit
		rowNoStatus = m.clip(rowNoStatus)
	}
	row := rowNoStatus + padRight(statusStr, cols.status)
	// A pending remote refresh dims the whole row but keeps its live status
	// colour, which sets it apart from a muted, not-yet-read cached row.
	pending := verification == Checking

	switch {
	case verification == Unverified:
		return lipgloss.NewStyle().Foreground(common.ColorMuted).Width(m.width).Render(row)
	case verification == RemoteError && selected:
		return lipgloss.NewStyle().Background(common.ColorSurface).Foreground(common.ColorRed).Width(m.width).Render(row)
	case selected:
		return selectedStyle.Faint(pending).Width(m.width).Render(row)
	}
	plain := lipgloss.NewStyle().Faint(pending)
	return padRight(plain.Render(rowNoStatus)+plain.Foreground(statusColor).Render(statusStr), m.width)
}

// footerView renders everything below the table rows.
func (m *Model) footerView() [footerLines]string {
	helpPairs := []string{
		"↵", "manage",
		"space", "toggle group",
		"s", "search",
		"t", "filter",
		"1-6", "sort",
		"p/P", "pull",
		"f/F", "fetch",
		"d/D", "default",
	}
	if m.OpenCmd != "" {
		helpPairs = append(helpPairs, "o", "open")
	}
	helpPairs = append(helpPairs, "q", "quit")
	prefix, message := m.messageLine()
	messageLine, helpLine, _ := strings.Cut(components.StatusBar(m.width, helpPairs, prefix, message), "\n")
	return [...]string{m.rule(), messageLine, helpLine}
}

func (m *Model) rule() string { return strings.Repeat("─", m.width) }

// messageLine returns the content of the status bar's message line:
//
//  1. A transient message (operation result, bulk summary, "Scan complete")
//     hides everything else until it is cleared.
//  2. Otherwise, running discovery work and the selected row's remote error
//     share the line. Progress comes first, so that truncation cuts the reason
//     and never the sign that a scan is running; the reason has the line to
//     itself once the scan is over.
//
// The reason is looked up here rather than stored as a message: it then follows
// the selection and the row's state without any event having to update it.
func (m *Model) messageLine() (components.StyledPrefix, string) {
	if m.statusMsg != "" {
		return "", m.statusMsg
	}
	reason := m.selectedRemoteError()
	if m.progressMsg == "" {
		return "", reason
	}
	message := m.progressMsg
	if reason != "" {
		message += " · " + reason
	}
	return components.StyledPrefix(m.spinner + " "), message
}

// selectedRemoteError returns "name: reason" if the selected row is a remote
// error with a known reason, and "" otherwise.
func (m *Model) selectedRemoteError() string {
	repo, ok := m.SelectedRepo()
	if !ok {
		return ""
	}
	reason := m.RemoteErrorReason(repo.Path)
	if reason == "" {
		return ""
	}
	// The status bar shows one line only, and a directory name may contain breaks.
	return git.Sanitize(repo.Name) + ": " + reason
}

func (m *Model) worktreeMarker(row tableRow) string {
	if m.collapsed[row.groupKey] {
		return "▶"
	}
	return "▼"
}
