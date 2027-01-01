package manageview

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/viewport"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/yachiko/fossor/internal/git"
)

// syntheticDiff returns a one-file diff with n changed or context lines.
func syntheticDiff(n int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "diff --git a/go.sum b/go.sum\nindex 1..2 100644\n--- a/go.sum\n+++ b/go.sum\n@@ -1,%d +1,%d @@\n", n, n)
	for i := range n {
		fmt.Fprintf(&b, "%cexample.com/module/number%d v1.2.3/go.mod h1:0123456789abcdef=\n", "+- "[i%3], i)
	}
	return b.String()
}

func BenchmarkColorizeDiff(b *testing.B) {
	profile := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor) // tests have no terminal, so no colours
	b.Cleanup(func() { lipgloss.SetColorProfile(profile) })

	for _, bm := range []struct{ name, raw string }{
		{"lines=1k", syntheticDiff(1_000)},
		{"lines=20k", syntheticDiff(20_000)},
		{"lines=50k", syntheticDiff(50_000)},
		{"lines=500k", syntheticDiff(500_000)},
		{"single-line=4MiB", "@@ -1 +1 @@\n+" + strings.Repeat("var a=1;", 4<<20/8) + "\n"},
	} {
		b.Run("colorize/"+bm.name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(bm.raw)))
			for b.Loop() {
				colorizeDiff(bm.raw)
			}
		})
		// The viewport splits and measures every line when its content is set.
		b.Run("set-content/"+bm.name, func(b *testing.B) {
			content := colorizeDiff(bm.raw)
			view := viewport.New(80, 20)
			b.ReportAllocs()
			for b.Loop() {
				view.SetContent(content)
			}
			b.ReportMetric(float64(len(content)), "content-bytes")
		})
	}
}

// BenchmarkApplyDiff measures what Update does with the largest loaded diff.
func BenchmarkApplyDiff(b *testing.B) {
	m := New(nil, git.RepoInfo{Path: "/repo"}, true)
	m.changes = []git.ChangeInfo{{DestinationPath: "go.sum"}}
	msg := diffLoadedMsg{path: "go.sum", content: diffContent(git.Diff{Text: syntheticDiff(git.MaxDiffLines)})}
	b.ReportAllocs()
	for b.Loop() {
		m.HandleInternalMsg(msg)
	}
}
