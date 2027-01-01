package manageview

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/yachiko/fossor/internal/git"
)

// fullModel has more of everything than fits on a screen.
func fullModel(tab int) *Model {
	m := newConfirmModel(tab)
	m.Repo.Name = "the-repository"
	m.changes, m.stashEntries, m.branches = nil, nil, nil
	for i := range 60 {
		name := fmt.Sprintf("%d/%s", i, strings.Repeat("目录/long name ", i%9))
		m.changes = append(m.changes, git.ChangeInfo{Staged: 'M', Unstaged: 'M', DestinationPath: name, IsSubmodule: i%5 == 4})
		m.stashEntries = append(m.stashEntries, git.StashInfo{Commit: name, Ref: fmt.Sprintf("stash@{%d}", i), Message: name})
		m.branches = append(m.branches, git.BranchInfo{Name: name, LastMsg: name, LastDate: "3 months ago", Ahead: i, Behind: i, Merged: true})
	}
	m.fileCursor, m.stashCursor, m.branchCursor = 30, 30, 30
	m.Repo.Changes = len(m.changes)
	diff := diffContent(git.Diff{Text: "@@ -1 +1 @@\n" + strings.Repeat("+目录 a long line of a diff\n", 60)})
	showDiff(&m.diffView, diff)
	showDiff(&m.stashDiffView, diff)
	showDiff(&m.commitDiffView, diff)
	m.commitsView.SetContent(strings.Repeat("  abc1234 a commit 目录\n", 200))
	return &m
}

var errLong = errors.New("fatal: " + strings.Repeat("目录 long ", 60) + "\nhint: a\nhint: b\nhint: c\nhint: d\nhint: e")

// screens lists every state that changes the layout of a tab.
var screens = []struct {
	name string
	tabs []int // nil for all
	set  func(*Model)
}{
	{"normal", nil, func(*Model) {}},
	{"new branch", []int{TabBranches}, func(m *Model) { m.Update(runeKey('n')); typeText(m, strings.Repeat("name", 20)) }},
	{"rename", []int{TabBranches}, func(m *Model) { m.Update(runeKey('r')) }},
	{"rename without a name", []int{TabBranches}, func(m *Model) { m.Update(runeKey('r')); m.Update(tea.KeyMsg{Type: tea.KeyEnter}) }},
	{"action input", []int{TabStatus}, func(m *Model) { m.Update(runeKey('k')); typeText(m, "abc") }},
	{"commit editor", []int{TabStatus}, func(m *Model) { m.Update(runeKey('c')); typeText(m, strings.Repeat("目 text ", 20)) }},
	{"prompt", []int{TabStatus}, func(m *Model) { m.Update(runeKey('Z')) }},
	{"prompt for a file", []int{TabStatus}, func(m *Model) { m.fileCursor = 8; m.Update(runeKey('x')) }},
	{"prompt for a stash", []int{TabStash}, func(m *Model) { m.Update(runeKey('d')) }},
	{"prompt for a branch", []int{TabBranches}, func(m *Model) { m.Update(runeKey('D')) }},
	{"action running", nil, func(m *Model) { m.running = strings.Repeat("目 run ", 20) }},
	{"status message", nil, func(m *Model) { m.SetStatus(strings.Repeat("目 status ", 20)) }},
	{"list errors", nil, func(m *Model) {
		m.changesErr, m.commitsErr, m.stashErr, m.branchesErr = errLong, errLong, errLong, errLong
	}},
	{"diff errors", nil, func(m *Model) { m.diffErr, m.stashDiffErr = errLong, errLong }},
	{"loading or empty", nil, func(m *Model) {
		m.changes, m.stashEntries, m.branches = nil, nil, nil
		m.commitsLoaded, m.branchesLoaded = false, false
	}},
}

var results = []struct {
	name string
	set  func(*Model)
}{
	{"no result", func(*Model) {}},
	{"error", func(m *Model) { m.showResult("delete", "", errLong) }},
	{"lock hint", func(m *Model) {
		m.showResult("stage", "", errors.New("fatal: Unable to create '/r/.git/index.lock': File exists.\n\na\nb\nc\nd"))
	}},
}

// eachScreen calls check for every tab in every state.
func eachScreen(t *testing.T, check func(t *testing.T, newScreen func(width, height int) *Model)) {
	for tab, tabName := range tabNames {
		for _, screen := range screens {
			if screen.tabs != nil && screen.tabs[0] != tab {
				continue
			}
			for _, result := range results {
				t.Run(tabName+"/"+screen.name+"/"+result.name, func(t *testing.T) {
					check(t, func(width, height int) *Model {
						m := fullModel(tab)
						m.SetSize(width, height)
						result.set(m)
						screen.set(m)
						return m
					})
				})
			}
		}
	}
}

// Terminals report tiny sizes for a moment while starting or being resized, so
// one view goes through all of them, in an order that is random but fixed.
func TestEverySizeRenders(t *testing.T) {
	var sizes [][2]int
	for _, width := range []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 40, minWidth, 101, 160} {
		for _, height := range []int{0, 1, 2, 3, 4, 5, 6, minHeight - 1, minHeight, 50} {
			sizes = append(sizes, [2]int{width, height})
		}
	}
	scroll := []tea.KeyType{tea.KeyPgUp, tea.KeyPgDown, tea.KeyUp, tea.KeyDown}

	eachScreen(t, func(t *testing.T, newScreen func(width, height int) *Model) {
		t.Parallel()
		random := rand.New(rand.NewPCG(1, 2))
		sizes := slices.Clone(sizes)
		random.Shuffle(len(sizes), func(i, j int) { sizes[i], sizes[j] = sizes[j], sizes[i] })
		m := newScreen(0, 0)
		for _, size := range sizes {
			width, height := size[0], size[1]
			m.SetSize(width, height)
			view := m.View() // must not panic
			if got := lipgloss.Height(view); width >= minWidth && height >= minHeight && got > height {
				t.Errorf("%dx%d: frame has %d lines:\n%s", width, height, got, view)
			}
			if m.mode != modeConfirm { // a key would answer the prompt
				m.Update(tea.KeyMsg{Type: scroll[random.IntN(len(scroll))]})
			}
		}
	})
}

// The editor and the panels are also sized when they open.
func TestScreensOpenAtTinySizes(t *testing.T) {
	eachScreen(t, func(t *testing.T, newScreen func(width, height int) *Model) {
		t.Parallel()
		for _, width := range []int{1, 4, 7} {
			newScreen(width, 1).View()
		}
	})
}

func TestSelectedRowIsVisibleAmongWideNames(t *testing.T) {
	for tab, want := range map[int]string{TabStatus: "> MM 30/", TabStash: "> stash@{30}", TabBranches: "> 30/"} {
		m := fullModel(tab)
		m.SetSize(minWidth, minHeight)
		if view := m.View(); !strings.Contains(view, want) {
			t.Errorf("tab %d: %q is not visible:\n%s", tab, want, view)
		}
	}
}
