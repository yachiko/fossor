package git

import (
	"context"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// limitedDiff feeds input to a diffWriter in chunks of the given size.
func limitedDiff(input string, chunk, maxLines, maxBytes, maxLineBytes int) (Diff, int) {
	stops := 0
	w := &diffWriter{maxLines: maxLines, maxBytes: maxBytes, maxLineBytes: maxLineBytes, stop: func() { stops++ }}
	for len(input) > 0 {
		n := min(chunk, len(input))
		if _, err := w.Write([]byte(input[:n])); err != nil {
			break
		}
		input = input[n:]
	}
	return w.diff(), stops
}

func TestDiffWriterLimits(t *testing.T) {
	const big = 1000
	tests := []struct {
		name                          string
		input                         string
		maxLines, maxBytes, maxLength int
		want                          Diff
	}{
		{"empty", "", big, big, big, Diff{}},
		{"exactly at every limit", "abc\nabc\n", 2, 8, 3, Diff{Text: "abc\nabc\n"}},
		{"no final newline", "abc\nab", 2, 6, 3, Diff{Text: "abc\nab"}},
		{"too many lines", "a\nb\nc", 2, big, big, Diff{Text: "a\nb\n", StoppedAt: DiffLimitLines}},
		{"too many bytes, cut at a line", "abc\ndef\n", big, 6, big, Diff{Text: "abc\n", StoppedAt: DiffLimitBytes}},
		{"too many bytes after a full line", "abc\ndef\n", big, 4, big, Diff{Text: "abc\n", StoppedAt: DiffLimitBytes}},
		{"long line, then more", "abcdef\nxy\n", big, big, 3, Diff{Text: "abc\nxy\n", LongLines: true}},
		{"long last line", "x\nabcdef", big, big, 3, Diff{Text: "x\nabc", LongLines: true}},
		{"long line beyond the byte limit", "x\nabcdefgh", big, 8, 3, Diff{Text: "x\nabc", StoppedAt: DiffLimitBytes, LongLines: true}},
		{"2-byte character at the cut", "aéé\n", big, big, 4, Diff{Text: "aé\n", LongLines: true}},
		{"3-byte character at the cut", "日本\n", big, big, 5, Diff{Text: "日\n", LongLines: true}},
		{"4-byte character at the cut", "a🚀\n", big, big, 4, Diff{Text: "a\n", LongLines: true}},
		{"character ends at the cut", "日本\n", big, big, 3, Diff{Text: "日\n", LongLines: true}},
		{"invalid bytes are kept", "\xff\xffabc\n", big, big, 2, Diff{Text: "\xff\xff\n", LongLines: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, chunk := range []int{1, 2, 3, 5, big} {
				got, stops := limitedDiff(tt.input, chunk, tt.maxLines, tt.maxBytes, tt.maxLength)
				if got != tt.want {
					t.Errorf("chunks of %d: got %+v, want %+v", chunk, got, tt.want)
				}
				wantStops := 0
				if tt.want.StoppedAt != DiffLimitNone {
					wantStops = 1
				}
				if stops != wantStops {
					t.Errorf("chunks of %d: stop called %d times, want %d", chunk, stops, wantStops)
				}
			}
		})
	}
}

// diffKinds returns each way a diff is read, all showing content as new text.
func diffKinds(t *testing.T, content string) map[string]func() (Diff, error) {
	t.Helper()
	ctx := context.Background()

	r := newDiffRepo(t)
	r.write("tracked.txt", "")
	r.commitAll()
	r.write("tracked.txt", content)
	r.git("stash")
	r.write("tracked.txt", content)
	r.git("add", "tracked.txt")
	r.write("untracked.txt", content)

	unborn := newUnbornRepo(t)
	unborn.write("staged.txt", content)
	unborn.git("add", "staged.txt")

	tracked, untracked, staged := r.change("tracked.txt"), r.change("untracked.txt"), unborn.change("staged.txt")
	return map[string]func() (Diff, error){
		"tracked":   func() (Diff, error) { return r.g.GetFileDiff(ctx, r.dir, tracked) },
		"untracked": func() (Diff, error) { return r.g.GetFileDiff(ctx, r.dir, untracked) },
		"unborn":    func() (Diff, error) { return unborn.g.GetFileDiff(ctx, unborn.dir, staged) },
		"staged":    func() (Diff, error) { return r.g.GetStagedDiff(ctx, r.dir) },
		"stash":     func() (Diff, error) { return r.g.GetStashDiff(ctx, r.dir, r.git("rev-parse", "stash@{0}")) },
	}
}

func TestDiffsAreTruncated(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    Diff // without Text
	}{
		{"lines", strings.Repeat("line\n", 4*MaxDiffLines), Diff{StoppedAt: DiffLimitLines}},
		{"bytes", strings.Repeat(strings.Repeat("ż", 500)+"\n", 2*MaxDiffBytes/1000), Diff{StoppedAt: DiffLimitBytes}},
		{"one long line", strings.Repeat("日", MaxDiffBytes), Diff{StoppedAt: DiffLimitBytes, LongLines: true}},
		{"long line within the byte limit", strings.Repeat("日", MaxDiffLineBytes) + "\nafter\n", Diff{LongLines: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for kind, read := range diffKinds(t, tt.content) {
				start := time.Now()
				got, err := read()
				if err != nil {
					t.Errorf("%s: truncation reported as an error: %v", kind, err)
					continue
				}
				if elapsed := time.Since(start); elapsed > 10*time.Second {
					t.Errorf("%s: took %v", kind, elapsed)
				}
				if got.StoppedAt != tt.want.StoppedAt || got.LongLines != tt.want.LongLines || !got.Truncated() {
					t.Errorf("%s: StoppedAt = %v, LongLines = %v", kind, got.StoppedAt, got.LongLines)
				}
				if lines := strings.Count(got.Text, "\n"); lines > MaxDiffLines || tt.want.StoppedAt == DiffLimitLines && lines != MaxDiffLines {
					t.Errorf("%s: %d lines", kind, lines)
				}
				if len(got.Text) > MaxDiffBytes || !utf8.ValidString(got.Text) {
					t.Errorf("%s: %d bytes, valid UTF-8 = %v", kind, len(got.Text), utf8.ValidString(got.Text))
				}
				for line := range strings.Lines(got.Text) {
					if len(strings.TrimSuffix(line, "\n")) > MaxDiffLineBytes {
						t.Errorf("%s: a line has %d bytes", kind, len(line))
					}
				}
				if !strings.Contains(got.Text, "diff --git") {
					t.Errorf("%s: the start of the diff is missing", kind)
				}
				if tt.want.StoppedAt == DiffLimitNone && !strings.Contains(got.Text, "\n+after\n") {
					t.Errorf("%s: reading did not continue after the long line", kind)
				}
			}
		})
	}
}

func TestDiffsUnderTheLimitsAreUnchanged(t *testing.T) {
	r := newDiffRepo(t)
	r.write("file.txt", "")
	r.write("wide.txt", "")
	r.commitAll()
	r.write("file.txt", strings.Repeat("some line with trailing space \n", MaxDiffLines-100))
	r.write("wide.txt", strings.Repeat("x", MaxDiffLineBytes-len("+\r"))+"\r\nno final newline")
	r.git("add", "-A")

	want, err := r.g.runRaw(context.Background(), r.dir, "diff", "--cached")
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.g.GetStagedDiff(context.Background(), r.dir)
	if err != nil {
		t.Fatal(err)
	}
	if got != (Diff{Text: want}) {
		t.Errorf("diff differs from git's output: %d bytes, want %d; StoppedAt = %v, LongLines = %v",
			len(got.Text), len(want), got.StoppedAt, got.LongLines)
	}
}
