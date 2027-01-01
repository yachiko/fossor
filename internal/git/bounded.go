package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Limits on how much of a diff is read from Git. A diff is a preview here, so
// they only need to exceed what someone would scroll through, while keeping the
// work and memory spent on a lockfile or vendored update small.
const (
	// MaxDiffLines dominates the cost of styling a diff, which grows with its
	// line count, and of the styled copy the UI keeps.
	MaxDiffLines = 20_000
	// MaxDiffBytes counts what is read, including the parts of long lines that
	// are dropped. 20,000 ordinary source lines stay below it.
	MaxDiffBytes = 2 << 20
	// MaxDiffLineBytes keeps one minified line from using up the byte limit. It
	// is wider than any terminal, and the diff panels do not scroll sideways.
	MaxDiffLineBytes = 4 << 10
)

// DiffLimit identifies the limit at which reading a diff stopped.
type DiffLimit int

const (
	DiffLimitNone  DiffLimit = iota // read to the end
	DiffLimitLines                  // stopped after MaxDiffLines
	DiffLimitBytes                  // stopped after MaxDiffBytes
)

// Diff is the raw text of a diff, shortened when it exceeds the diff limits.
// Text is cut only between lines or, for a long line, between characters.
type Diff struct {
	Text      string
	StoppedAt DiffLimit
	// LongLines reports that lines lost their end at MaxDiffLineBytes.
	LongLines bool
}

// Truncated reports whether anything is missing from Text.
func (d Diff) Truncated() bool {
	return d.StoppedAt != DiffLimitNone || d.LongLines
}

// runDiff is runRaw for commands that print a diff. It stops reading at the
// diff limits and then kills Git, which is not an error. When ctx ends first,
// the error wraps ctx.Err().
func (g *ExecGit) runDiff(ctx context.Context, path string, args ...string) (Diff, error) {
	command := args[0]
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	out := &diffWriter{
		maxLines: MaxDiffLines, maxBytes: MaxDiffBytes, maxLineBytes: MaxDiffLineBytes,
		stop: stop,
	}
	// Without this, diffing the working tree also updates the index, and the lock
	// that takes can make a local action running at the same time fail.
	args = append([]string{"-c", "diff.autoRefreshIndex=false"}, args...)
	err := runGitTo(runCtx, out, path, args...)
	if out.stoppedAt != DiffLimitNone {
		err = nil // the exit status only describes how Git was stopped
	}
	if ctxErr := ctx.Err(); ctxErr != nil && (err != nil || out.stoppedAt != DiffLimitNone) {
		// A killed process reports only its signal.
		err = fmt.Errorf("git %s: %w", command, ctxErr)
	}
	return out.diff(), err
}

var errDiffLimit = errors.New("diff limit reached")

// diffWriter collects a diff up to its limits. The first byte beyond the line
// or byte limit calls stop and fails the write, which also makes os/exec close
// its end of the pipe, so Git cannot block on output nobody reads.
type diffWriter struct {
	maxLines, maxBytes, maxLineBytes int
	stop                             func()

	text      strings.Builder
	line      []byte // current line, at most maxLineBytes
	dropping  bool   // the rest of the current line is being dropped
	lines     int    // complete lines
	read      int
	stoppedAt DiffLimit
	longLines bool // some line was cut
}

func (w *diffWriter) Write(p []byte) (int, error) {
	total := len(p)
	for len(p) > 0 {
		switch {
		case w.stoppedAt != DiffLimitNone:
			return total - len(p), errDiffLimit
		case w.lines == w.maxLines:
			w.stopAt(DiffLimitLines)
			continue
		case w.read == w.maxBytes:
			w.stopAt(DiffLimitBytes)
			continue
		}
		chunk := p[:min(len(p), w.maxBytes-w.read)]
		newline := bytes.IndexByte(chunk, '\n')
		if newline >= 0 {
			chunk = chunk[:newline]
		}
		w.appendToLine(chunk)
		consumed := len(chunk)
		if newline >= 0 {
			consumed++
			w.endLine("\n")
			w.lines++
		}
		w.read += consumed
		p = p[consumed:]
	}
	return total, nil
}

func (w *diffWriter) stopAt(limit DiffLimit) {
	w.stoppedAt = limit
	w.stop()
}

func (w *diffWriter) appendToLine(chunk []byte) {
	if w.dropping {
		return
	}
	if room := w.maxLineBytes - len(w.line); len(chunk) > room {
		w.line = trimPartialRune(append(w.line, chunk[:room]...))
		w.dropping = true
		w.longLines = true
		return
	}
	w.line = append(w.line, chunk...)
}

func (w *diffWriter) endLine(terminator string) {
	w.text.Write(w.line)
	w.text.WriteString(terminator)
	w.line = w.line[:0]
	w.dropping = false
}

// diff returns what was collected. It must be called once, after the last write.
func (w *diffWriter) diff() Diff {
	// A line interrupted by the byte limit is dropped, unless it had already
	// reached its own limit and is as complete as it would ever be.
	if w.stoppedAt == DiffLimitNone || w.dropping {
		w.endLine("")
	}
	return Diff{Text: w.text.String(), StoppedAt: w.stoppedAt, LongLines: w.longLines}
}

// trimPartialRune drops a UTF-8 sequence cut off at the end of b. Bytes that
// are not valid UTF-8 to begin with are kept.
func trimPartialRune(b []byte) []byte {
	for i := len(b) - 1; i >= 0 && i >= len(b)-utf8.UTFMax; i-- {
		if utf8.RuneStart(b[i]) {
			if !utf8.FullRune(b[i:]) {
				return b[:i]
			}
			break
		}
	}
	return b
}
