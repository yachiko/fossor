package manageview

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/yachiko/fossor/internal/git"
)

const (
	confirmHint = " (y to confirm, any key to cancel)"
	// confirmShortHint replaces confirmHint on terminals too narrow for both the
	// full hint and the prompt itself.
	confirmShortHint = " (y to confirm)"
	// confirmMinTarget keeps some of the target visible on narrow terminals.
	confirmMinTarget = 8
)

// confirmation is the pending y/n prompt shown while the model is in
// modeConfirm. Everything needed to run the action is captured when the prompt
// opens, so a list reload cannot redirect it to another item.
type confirmation struct {
	verb   string // text before the quoted target, e.g. "Force-delete branch"
	target string // raw (unsanitized) file path, stash, branch or action name; "" for none
	detail string // text after the target, before the question mark
	accept func(*Model) tea.Cmd

	// stashRef marks a target addressed by its position in the stash list. The
	// ref may name a different stash once the list changes, so a reload cancels
	// the prompt.
	stashRef bool
}

// askConfirm opens the prompt. Nothing runs until the user presses y.
func (m *Model) askConfirm(c confirmation) tea.Cmd {
	m.mode = modeConfirm
	m.confirm = c
	return nil
}

func (m *Model) closeConfirm() {
	m.mode = modeNormal
	m.confirm = confirmation{}
}

func (m *Model) updateConfirm(msg tea.Msg) tea.Cmd {
	kmsg, ok := msg.(tea.KeyMsg)
	if !ok {
		return nil
	}
	accept := m.confirm.accept
	m.closeConfirm()
	switch kmsg.String() {
	case "y", "Y":
		return accept(m)
	}
	return nil
}

// confirmLine renders the open prompt as exactly one line plus its newline, or
// "" when no prompt is open.
func (m *Model) confirmLine() string {
	if m.mode != modeConfirm {
		return ""
	}
	before, after := "  "+m.confirm.verb, m.confirm.detail+"?"
	// Sanitize keeps tabs, whose terminal width is unpredictable.
	target := strings.ReplaceAll(git.Sanitize(m.confirm.target), "\t", " ")
	minTarget := 0
	if target != "" {
		before, after = before+` "`, `"`+after
		minTarget = min(lipgloss.Width(target), confirmMinTarget)
	}
	room := m.width - lipgloss.Width(before) - lipgloss.Width(after)
	hint := confirmHint
	if room-lipgloss.Width(hint) < minTarget {
		hint = confirmShortHint
	}
	room = max(room-lipgloss.Width(hint), minTarget)
	line := before + truncateMiddle(target, room) + after + hint
	return warnStyle.MaxWidth(m.width).Render(line) + "\n"
}

// truncateMiddle shortens s to at most width terminal cells, keeping both ends:
// the end of a path names the file, the start of a stash label names its ref.
func truncateMiddle(s string, width int) string {
	if lipgloss.Width(s) <= width {
		return s
	}
	const ellipsis = "..."
	runes := []rune(s)
	room := width - len(ellipsis)
	head, tail := 0, len(runes)
	for lipgloss.Width(string(runes[:head+1])) <= room/2 {
		head++
	}
	room -= lipgloss.Width(string(runes[:head]))
	for tail > head && lipgloss.Width(string(runes[tail-1:])) <= room {
		tail--
	}
	return string(runes[:head]) + ellipsis + string(runes[tail:])
}
