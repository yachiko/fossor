package git

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yachiko/fossor/internal/gittest"
)

// BenchmarkDiscoverBuffer measures a local scan by real Git for several sizes of
// the result channel. The consumer stands for the UI: it takes one result, or all
// that are queued up to maxBatch, and then spends a frame's time. Besides the time
// until the channel closes, it reports from the scan's own record when the last
// status was read and how long the workers waited for the consumer in total.
func BenchmarkDiscoverBuffer(b *testing.B) {
	const frame = time.Millisecond
	const maxBatch = 256 // the most the UI takes at once
	for _, repos := range []int{200, 2000} {
		root := b.TempDir()
		makeRepositories(b, root, repos)
		for _, consumer := range []struct {
			name  string
			batch int
		}{{"single", 1}, {"drain", maxBatch}} {
			for _, buffer := range []int{32, 256, 1024} {
				b.Run(fmt.Sprintf("repos=%d/%s/buffer=%d", repos, consumer.name, buffer), func(b *testing.B) {
					logPath := setDebugHome(b, "1")
					stop := StartDebugLog()
					defer stop()
					frames := 0
					for b.Loop() {
						ch := discover(context.Background(), DiscoveryOptions{RootDir: root, Git: NewExecGit()}, buffer)
						for range ch {
							for queued := min(len(ch), consumer.batch-1); queued > 0; queued-- {
								<-ch
							}
							frames++
							time.Sleep(frame)
						}
					}
					stop()

					var local, waited float64
					for _, raw := range readLines(b, logPath) {
						switch line := parseTimingLine(b, raw); line["event"] {
						case "local-summary":
							local += line.number(b, "wall_ms")
							waited += line.number(b, "ui_wait_ms")
						}
					}
					scans := float64(b.N)
					b.ReportMetric(local/scans, "local-ms/op")
					b.ReportMetric(waited/scans, "ui-wait-ms/op")
					b.ReportMetric(float64(frames)/scans, "frames/op")
				})
			}
		}
	}
}

// makeRepositories fills root with n copies of one small repository.
func makeRepositories(b *testing.B, root string, n int) {
	b.Helper()
	template := b.TempDir()
	gittest.Init(b, template)
	if err := os.RemoveAll(filepath.Join(template, ".git", "hooks")); err != nil {
		b.Fatal(err)
	}
	for i := range n {
		if err := os.CopyFS(filepath.Join(root, fmt.Sprintf("repo-%04d", i)), os.DirFS(template)); err != nil {
			b.Fatal(err)
		}
	}
}
