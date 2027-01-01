package ui

import (
	"fmt"
	"math/rand/v2"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/yachiko/fossor/internal/git"
	"github.com/yachiko/fossor/internal/ui/common"
)

var benchSizes = []int{50, 1000, 3000}

// benchRepos returns n repositories in random order. None is a linked worktree,
// so nothing that looks for one can stop early.
func benchRepos(n int) []git.RepoInfo {
	rng := rand.New(rand.NewPCG(1, uint64(n)))
	repos := make([]git.RepoInfo, n)
	for i := range repos {
		name := fmt.Sprintf("repo-%04d", i)
		repos[i] = git.RepoInfo{
			Path: "/repos/" + name, Name: name, CommonGitDir: "/repos/" + name + "/.git",
			Branch: "main", DefaultBranch: "main", Upstream: "origin/main",
			Behind: i % 3, Status: git.StatusUpToDate,
		}
		if repos[i].Behind > 0 {
			repos[i].Status = git.StatusBehind
		}
	}
	rng.Shuffle(n, func(i, j int) { repos[i], repos[j] = repos[j], repos[i] })
	return repos
}

// paintCache shows repos the way startDiscovery shows cached rows.
func paintCache(a *App, repos []git.RepoInfo) {
	a.mainScreen.Batch(func() {
		for _, repo := range repos {
			a.mainScreen.AddCachedRepo(repo)
		}
	})
}

// newBenchApp returns an app that renders in colour, as in a real terminal.
func newBenchApp(b *testing.B) *App {
	profile := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	b.Cleanup(func() { lipgloss.SetColorProfile(profile) })
	a := newDiscoveringApp()
	a.discovering = true
	a.Update(tea.WindowSizeMsg{Width: 160, Height: 50})
	return a
}

// benchResults returns everything discovery sends for repos: each repository's
// local result, the end of the local scan, and each repository's remote result.
func benchResults(repos []git.RepoInfo) []git.DiscoveryResult {
	var results []git.DiscoveryResult
	for _, repo := range repos {
		results = append(results, git.DiscoveryResult{Repo: repo, Path: repo.Path, Local: true})
	}
	results = append(results, git.DiscoveryResult{LocalDone: true})
	for _, repo := range repos {
		results = append(results, git.DiscoveryResult{Repo: repo, Path: repo.Path, Revision: 1})
	}
	return results
}

// BenchmarkDiscovery measures the UI work of a whole scan over rows painted
// from the cache: App.Update and App.View for every message of the discovery
// pump, while results are queued faster than the UI takes them. batch=1 is one
// message per result, batch=32 what the buffer of the discovery channel holds.
func BenchmarkDiscovery(b *testing.B) {
	for _, n := range benchSizes {
		for _, limit := range []int{1, 32, maxDiscoveryBatch} {
			b.Run(fmt.Sprintf("repos=%d/batch=%d", n, limit), func(b *testing.B) {
				repos := benchRepos(n)
				results := benchResults(repos)
				for range b.N {
					b.StopTimer()
					a := newBenchApp(b)
					paintCache(a, repos)
					ch := make(chan git.DiscoveryResult, len(results))
					for _, result := range results {
						ch <- result
					}
					close(ch)
					b.StartTimer()
					for a.discovering {
						a.Update(receiveDiscovery(ch, 0, limit))
						_ = a.View()
					}
				}
				b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*len(results)), "ns/result")
			})
		}
	}
}

// BenchmarkPaintCache measures showing the cached rows at startup.
func BenchmarkPaintCache(b *testing.B) {
	for _, n := range benchSizes {
		b.Run(fmt.Sprintf("repos=%d", n), func(b *testing.B) {
			repos := benchRepos(n)
			for range b.N {
				paintCache(newBenchApp(b), repos)
			}
		})
	}
}

// BenchmarkView measures one frame of a running scan.
func BenchmarkView(b *testing.B) {
	for _, n := range benchSizes {
		b.Run(fmt.Sprintf("repos=%d", n), func(b *testing.B) {
			a := newBenchApp(b)
			for _, repo := range benchRepos(n) {
				a.Update(common.RepoDiscoveredMsg{Repo: repo, Path: repo.Path, Local: true})
			}
			for b.Loop() {
				_ = a.View()
			}
		})
	}
}
