package mainscreen

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/yachiko/fossor/internal/git"
)

// Vertical budget of the screen. headerView and footerView return arrays of
// these lengths, so the lines drawn cannot differ from the lines reserved.
const (
	headerLines = 4 // title, search and filter, column names, rule
	footerLines = 3 // rule and the two lines of the status bar

	// minHeight is the smallest height that fits everything and one table row.
	// A lower terminal shows only the bottom lines of that frame.
	minHeight = headerLines + 1 + footerLines
)

// TableHeight returns the number of visible table rows, at least one.
func (m *Model) TableHeight() int {
	return max(m.height, minHeight) - headerLines - footerLines
}

// Column widths. Name takes whatever the other columns leave.
const (
	colIndent   = 2
	colWorktree = 1
	colName     = 12 // minimum next to other columns than Status
	colBranch   = 20
	colAhead    = 7
	colBehind   = 7
	colChanges  = 9
	colStatus   = 14

	colNameMin   = 8 // next to Status only
	colBranchMin = 10
)

// columns holds the width of each table column; 0 means hidden.
type columns struct {
	lead                                         int // indent and worktree marker
	name, branch, ahead, behind, changes, status int
}

// layoutColumns fits the columns into width. What does not fit gives way in
// this order, least important first:
//
//  1. Branch shrinks from 20 to 10 cells.
//  2. Changes, Ahead, Behind and then Branch are hidden. The status still tells
//     which of the counts are not zero.
//  3. Name shrinks from 12 to 8 cells.
//  4. Status is hidden, below 25 cells (27 with worktree markers). Only the name
//     is left.
//
// Space that hiding a column frees goes to Branch up to its full width, then to
// Name. From 76 cells (78 with markers) on, only Name varies.
func layoutColumns(width int, worktrees bool) columns {
	c := columns{
		lead: colIndent, name: colName, branch: colBranchMin,
		ahead: colAhead, behind: colBehind, changes: colChanges, status: colStatus,
	}
	if worktrees {
		c.lead += colWorktree + 1
	}
	for _, least := range []*int{&c.changes, &c.ahead, &c.behind, &c.branch} {
		if c.total() <= width {
			break
		}
		*least = 0
	}
	if c.total()-width > colName-colNameMin {
		c.status = 0
	}
	if c.branch > 0 {
		c.branch = min(colBranch, c.branch+width-c.total())
	}
	c.name = max(0, c.name+width-c.total())
	return c
}

// total is the width of a table line: each column but the first follows a space.
func (c columns) total() int {
	total := c.lead + c.name
	for _, w := range []int{c.branch, c.ahead, c.behind, c.changes, c.status} {
		if w > 0 {
			total += 1 + w
		}
	}
	return total
}

// line lays out the cells in front of the status, and the space that separates
// them from it. It pads cells but does not cut them.
func (c columns) line(marker, name, branch, ahead, behind, changes string) string {
	var b strings.Builder
	b.WriteString(strings.Repeat(" ", colIndent))
	if c.lead > colIndent {
		b.WriteString(padRight(marker, colWorktree) + " ")
	}
	b.WriteString(padRight(name, c.name))
	if c.branch > 0 {
		b.WriteString(" " + padRight(branch, c.branch))
	}
	if c.ahead > 0 {
		b.WriteString(" " + padLeft(ahead, c.ahead))
	}
	if c.behind > 0 {
		b.WriteString(" " + padLeft(behind, c.behind))
	}
	if c.changes > 0 {
		b.WriteString(" " + padLeft(changes, c.changes))
	}
	if c.status > 0 {
		b.WriteString(" ")
	}
	return b.String()
}

// Widths below are display widths in terminal cells, not bytes or runes.

func padding(s string, width int) string {
	return strings.Repeat(" ", max(0, width-lipgloss.Width(s)))
}

func padRight(s string, width int) string { return s + padding(s, width) }
func padLeft(s string, width int) string  { return padding(s, width) + s }

// truncate cuts a table cell to width.
func truncate(s string, width int) string {
	if width <= 3 {
		return ansi.Truncate(s, width, "")
	}
	return ansi.Truncate(s, width, "...")
}

// clip cuts a whole line, which may be styled, to the width of the screen.
func (m *Model) clip(line string) string {
	return ansi.Truncate(line, m.width, "…")
}

// displayText makes repo-supplied text safe to print and to measure: a tab has
// no width of its own, so it becomes the four spaces lipgloss would print.
func displayText(s string) string {
	return strings.ReplaceAll(git.Sanitize(s), "\t", "    ")
}
