package mainscreen

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/yachiko/fossor/internal/git"
)

// awkwardNames are longer than any column, or wider or narrower on screen than
// their number of bytes or runes suggests.
var awkwardNames = []string{
	"api",
	strings.Repeat("long-name-", 30),
	strings.Repeat("with spaces ", 20),
	strings.Repeat("日本語リポジトリ", 12),
	strings.Repeat("e\u0301", 60),
	strings.Repeat("👩‍💻🇵🇱❤️", 20),
	"tab\there\tand\tthere" + strings.Repeat("\t", 30),
	"break\nescape\x1b[2Jinvalid\xff\xfe",
}

// frameStates prepares a model for each state the layout has to cope with.
var frameStates = map[string]func(m *Model){
	"empty":    func(*Model) {},
	"scanning": func(m *Model) { fill(m, 3); m.SetSpinner("⣾ "); m.SetProgress("Scanning... (3 repos found)") },
	"cached": func(m *Model) {
		for i, name := range awkwardNames {
			m.AddCachedRepo(git.RepoInfo{Path: fmt.Sprint("/", i), Name: name, Branch: name, Status: git.StatusBehind})
		}
	},
	"filter":       func(m *Model) { fill(m, 40); m.filterMode = FilterNonDefault; m.refilter() },
	"search":       func(m *Model) { fill(m, 40); press(m, "s") },
	"long search":  func(m *Model) { fill(m, 40); press(m, "s", strings.Repeat("日本", 50)) },
	"no match":     func(m *Model) { fill(m, 40); m.filterMode = FilterDirty; press(m, "s", "nothing") },
	"top":          func(m *Model) { fill(m, 90) },
	"middle":       func(m *Model) { fill(m, 90); m.cursor = 45; m.clampCursor() },
	"end":          func(m *Model) { fill(m, 90); press(m, "G") },
	"groups":       func(m *Model) { fillGroups(m) },
	"group header": func(m *Model) { fillGroups(m); press(m, "G") },
	"collapsed":    func(m *Model) { fillGroups(m); press(m, " ", "G", " ") },
	"message":      func(m *Model) { fill(m, 40); m.SetStatus("pull api: done", 1) },
	"long message": func(m *Model) { fill(m, 40); m.SetStatus(strings.Repeat("cannot pull 日本 ", 40)+"\nhint", 1) },
	"remote error": func(m *Model) {
		fill(m, 40)
		repo, _ := m.SelectedRepo()
		m.SetRemoteError(repo.Path, strings.Repeat("Could not resolve host ", 20))
		m.SetProgress("Refreshing remotes: 1/40")
	},
	"sorted by behind": func(m *Model) { fill(m, 40); press(m, "4") },
	"huge counts": func(m *Model) {
		m.UpdateRepo(git.RepoInfo{Path: "/x", Name: "x", Status: git.StatusAhead, Ahead: 1 << 40, Behind: 1 << 40, Changes: 1 << 40})
	},
}

func press(m *Model, keys ...string) {
	for _, key := range keys {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)})
	}
}

// fill adds n repositories with awkward names in every verification state.
func fill(m *Model, n int) {
	for i := range n {
		name := awkwardNames[i%len(awkwardNames)]
		repo := git.RepoInfo{
			Path: fmt.Sprintf("/repos/%02d", i), Name: name, Branch: name, DefaultBranch: "main",
			Ahead: i, Behind: i % 3, Changes: i % 5, Status: git.RepoStatus(i % int(git.StatusError+1)),
		}
		m.UpdateRepo(repo)
		m.SetVerification(repo.Path, VerificationState(i%4))
	}
}

// fillGroups adds a worktree group with a root, which sorts first, and one
// without, which sorts last.
func fillGroups(m *Model) {
	for i, name := range awkwardNames {
		m.UpdateRepo(git.RepoInfo{Path: fmt.Sprint("/a", i), Name: "0" + name, CommonGitDir: "/a", LinkedWorktree: i > 0, Status: git.StatusAhead})
	}
	for i := range 2 {
		m.UpdateRepo(git.RepoInfo{Path: fmt.Sprint("/z", i), Name: "～" + awkwardNames[3], CommonGitDir: "/z", LinkedWorktree: true, Status: git.StatusAhead})
	}
}

// TestFrameFitsTerminal checks the frame of every state at every size: it is as
// high as the terminal and no line is wider. This holds below minHeight too.
func TestFrameFitsTerminal(t *testing.T) {
	// Every width up to 100 with two heights, and every fifth with all heights.
	var sizes [][2]int
	for w := 0; w <= 200; w++ {
		for h := 0; h <= 60; h++ {
			if w%5 == 0 && (h <= minHeight+2 || h%20 == 0) || w <= 100 && (h == minHeight-3 || h == 24) {
				sizes = append(sizes, [2]int{w, h})
			}
		}
	}
	for name, prepare := range frameStates {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := New(nil, "/home/日本語/"+strings.Repeat("deep/", 10), "code")
			m.SetSize(120, 20)
			prepare(&m)
			for _, size := range sizes {
				w, h := size[0], size[1]
				m.SetSize(w, h)
				view := m.View()
				if w == 0 || h == 0 {
					if view != "" {
						t.Fatalf("%dx%d: view = %q, want nothing", w, h, view)
					}
					continue
				}
				lines := strings.Split(view, "\n")
				if len(lines) != h {
					t.Fatalf("%dx%d: frame has %d lines:\n%s", w, h, len(lines), view)
				}
				for i, line := range lines {
					if got := lipgloss.Width(line); got > w {
						t.Fatalf("%dx%d: line %d is %d cells wide: %q", w, h, i, got, line)
					}
				}
			}
		})
	}
}

// TestUnsizedModelHandlesKeys covers keys and rows that arrive before the first
// window size, and sizes that make no sense.
func TestUnsizedModelHandlesKeys(t *testing.T) {
	for _, size := range [][2]int{{0, 0}, {-5, -5}, {1, 1}, {-1, 40}, {40, -1}} {
		m := New(nil, "/r", "")
		fill(&m, 20)
		m.SetSize(size[0], size[1])
		for _, key := range []string{"j", "G", "k", "g", "s", "x"} {
			press(&m, key)
			_ = m.View()
		}
		m = New(nil, "/r", "")
		m.SetSize(size[0], size[1])
		for _, key := range []tea.KeyType{tea.KeyPgDown, tea.KeyPgUp} {
			m.Update(tea.KeyMsg{Type: key})
			_ = m.View()
		}
	}
}

// The status bar sits on the last two lines and the table fills the rest.
func TestTableUsesFullHeight(t *testing.T) {
	m := New(nil, "/r", "")
	m.SetSize(120, 24)
	for i := range 40 {
		m.UpdateRepo(git.RepoInfo{Path: fmt.Sprint("/", i), Name: fmt.Sprintf("repo%02d", i), Status: git.StatusDirty})
	}
	lines := strings.Split(m.View(), "\n")
	rows := 0
	for _, line := range lines {
		if strings.HasPrefix(ansi.Strip(line), "  repo") {
			rows++
		}
	}
	if rows != 17 || m.TableHeight() != 17 {
		t.Errorf("24 lines show %d rows, TableHeight = %d, want 17", rows, m.TableHeight())
	}
	if last := ansi.Strip(lines[23]); !strings.Contains(last, "q quit") {
		t.Errorf("last line = %q, want the key help", last)
	}
}

func TestResizeKeepsCursorVisible(t *testing.T) {
	m := New(nil, "/r", "")
	m.SetSize(80, 40)
	for i := range 50 {
		m.UpdateRepo(git.RepoInfo{Path: fmt.Sprintf("/%02d", i), Name: fmt.Sprintf("repo%02d", i)})
	}
	m.cursor = 30
	m.clampCursor()
	m.SetSize(80, 12)
	if !strings.Contains(m.View(), "repo30") {
		t.Errorf("selected row is not visible after shrinking:\n%s", m.View())
	}
	press(&m, "G")
	m.SetSize(80, 40)
	if view := m.View(); !strings.Contains(view, "repo49") || !strings.Contains(view, "repo17") {
		t.Errorf("growing at the end of the list left rows blank:\n%s", view)
	}
}

func TestColumnPriority(t *testing.T) {
	all := []string{"Name", "Branch", "Ahead", "Behind", "Changes", "Status"}
	for _, tc := range []struct {
		width     int
		worktrees bool
		hidden    []string
		name      int
		branch    int
	}{
		{120, false, nil, 56, 20},
		{76, false, nil, 12, 20},
		{70, false, nil, 12, 14},
		{66, false, nil, 12, 10},
		{65, false, []string{"Changes"}, 12, 19},
		{55, false, []string{"Changes", "Ahead"}, 12, 17},
		{47, false, []string{"Changes", "Ahead", "Behind"}, 12, 17},
		{39, false, []string{"Changes", "Ahead", "Behind", "Branch"}, 22, 0},
		{29, false, []string{"Changes", "Ahead", "Behind", "Branch"}, 12, 0},
		{25, false, []string{"Changes", "Ahead", "Behind", "Branch"}, 8, 0},
		{24, false, []string{"Changes", "Ahead", "Behind", "Branch", "Status"}, 22, 0},
		{78, true, nil, 12, 20},
		{77, true, nil, 12, 19},
		{27, true, []string{"Changes", "Ahead", "Behind", "Branch"}, 8, 0},
	} {
		t.Run(fmt.Sprintf("width=%d/worktrees=%v", tc.width, tc.worktrees), func(t *testing.T) {
			m := New(nil, "/r", "")
			m.sortCol = -1 // no indicator
			m.SetSize(tc.width, 12)
			m.UpdateRepo(git.RepoInfo{Path: "/a", Name: "repo", Branch: "main", DefaultBranch: "main", LinkedWorktree: tc.worktrees, Status: git.StatusUpToDate})
			lines := strings.Split(ansi.Strip(m.View()), "\n")
			for _, column := range all {
				if got, want := strings.Contains(lines[2], column), !slices.Contains(tc.hidden, column); got != want {
					t.Errorf("column %s shown = %v, want %v in %q", column, got, want, lines[2])
				}
			}
			if !strings.Contains(lines[4], "repo") {
				t.Errorf("row = %q, want the name", lines[4])
			}
			if got, want := strings.Contains(lines[4], "Up to date"), tc.width > 24; got != want {
				t.Errorf("row = %q, status shown = %v, want %v", lines[4], got, want)
			}
			if c := layoutColumns(tc.width, tc.worktrees); c.name != tc.name || c.branch != tc.branch || c.total() != tc.width {
				t.Errorf("columns = %+v, total %d, want name %d and branch %d", c, c.total(), tc.name, tc.branch)
			}
		})
	}
}

// Columns line up whatever the names in front of them are made of.
func TestColumnsAlignByDisplayWidth(t *testing.T) {
	for _, width := range []int{45, 80, 120} {
		m := New(nil, "/r", "")
		m.SetSize(width, 30)
		for i, name := range awkwardNames {
			m.UpdateRepo(git.RepoInfo{Path: fmt.Sprint("/", i), Name: name, Branch: name, Status: git.StatusDirty})
		}
		rows := 0
		for _, line := range strings.Split(ansi.Strip(m.View()), "\n")[headerLines:] {
			before, _, ok := strings.Cut(line, "Dirty")
			if !ok {
				continue
			}
			rows++
			if got := lipgloss.Width(before); got != width-colStatus {
				t.Errorf("width %d: status starts at cell %d, want %d: %q", width, got, width-colStatus, line)
			}
		}
		if rows != len(awkwardNames) {
			t.Errorf("width %d: %d rows, want %d", width, rows, len(awkwardNames))
		}
	}
}

func TestLongSearchKeepsCursorAndFilterVisible(t *testing.T) {
	m := New(nil, "/r", "")
	m.SetSize(60, 20)
	fill(&m, 8)
	m.filterMode = FilterNonDefault
	press(&m, "s", strings.Repeat("x", 90)+"end")
	m.SetSize(50, 20)
	line := ansi.Strip(strings.Split(m.View(), "\n")[1])
	if !strings.Contains(line, "xend") || !strings.HasSuffix(line, "[Non-default]") {
		t.Errorf("search line = %q, want the end of the text and the filter", line)
	}
}
