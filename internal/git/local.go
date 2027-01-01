package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// LocalActionTimeout bounds each Git command of a local action. Local commands
// take milliseconds, but checking files out can run hooks and filters that build
// or download something (Git LFS, for example), and stopping those early leaves
// a half-updated working tree. Ten minutes is longer than such work takes, while
// a hook that hangs still ends eventually.
const LocalActionTimeout = 10 * time.Minute

// localStopGrace is how long a local command that is being stopped gets to
// remove its lock files before it is killed. It is also how long output is
// awaited from processes that a finished command left behind.
const localStopGrace = time.Second

// LocalOutput is what a successful local command printed.
type LocalOutput struct {
	Stdout, Stderr string
}

// Summary is the first line worth showing, or "" when there is none. Git reports
// what it did on either stream. A heading such as "Unstaged changes after
// reset:" says nothing on its own.
func (o LocalOutput) Summary() string {
	for _, text := range []string{o.Stderr, o.Stdout} {
		if lines := messageLines(text); len(lines) > 0 && !strings.HasSuffix(lines[0], ":") {
			return strings.TrimSpace(lines[0])
		}
	}
	return ""
}

// CommandError is a failed Git command together with what Git said about it.
type CommandError struct {
	Message string // as printed, possibly several lines; "" when Git said nothing
	Err     error
}

func (e *CommandError) Error() string {
	if e.Message == "" {
		return e.Err.Error()
	}
	return e.Message
}

func (e *CommandError) Unwrap() error { return e.Err }

// RunLocal runs a Git command that changes only the local repository. It has no
// terminal and cannot prompt: stdin is empty, output is captured, and on Unix it
// has its own session. A failure is a *CommandError.
//
// The command ends by itself, after LocalActionTimeout, or when ctx ends. Stopping
// it can leave a change half applied, so ctx should live as long as the
// application, not as long as a view.
func (g *ExecGit) RunLocal(ctx context.Context, path string, args ...string) (LocalOutput, error) {
	return runLocal(ctx, LocalActionTimeout, path, args...)
}

func runLocal(ctx context.Context, timeout time.Duration, path string, args ...string) (LocalOutput, error) {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "git", append([]string{"-C", path}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	detachGracefully(cmd)
	cmd.WaitDelay = localStopGrace
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	err := cmd.Run()
	if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState.Success() {
		err = nil // a hook left a background process behind
	}
	out := LocalOutput{Stdout: stdout.String(), Stderr: stderr.String()}
	if err == nil {
		return out, nil
	}
	if runCtx.Err() != nil {
		killLeftovers(cmd)
		if ctx.Err() == nil {
			return out, &CommandError{Err: fmt.Errorf("git %s stopped after %s: %w", args[0], timeout, runCtx.Err())}
		}
		return out, &CommandError{Err: fmt.Errorf("git %s: %w", args[0], ctx.Err())}
	}
	message := strings.TrimSpace(out.Stderr)
	// Merge conflicts are reported on stdout.
	if stdout := strings.TrimSpace(out.Stdout); stdout != "" && !explains(message) {
		message = strings.TrimSpace(message + "\n" + stdout)
	}
	return out, &CommandError{Message: message, Err: err}
}

// ErrorLines splits the text of err into at most limit lines and reports how
// many it left out. When there are too many, those in which Git states the error
// come first, then hints, then the rest; the chosen ones keep their order. They
// still need Sanitize before display.
func ErrorLines(err error, limit int) (lines []string, omitted int) {
	all := messageLines(err.Error())
	if len(all) <= limit {
		return all, 0
	}
	chosen := make([]bool, len(all))
	left := limit
	for _, wanted := range []func(string) bool{explains, isHint, func(string) bool { return true }} {
		for i, line := range all {
			if left > 0 && !chosen[i] && wanted(line) {
				chosen[i] = true
				left--
			}
		}
	}
	for i, line := range all {
		if chosen[i] {
			lines = append(lines, line)
		}
	}
	return lines, len(all) - len(lines)
}

func explains(s string) bool {
	return strings.Contains(s, "error: ") || strings.Contains(s, "fatal: ") || strings.Contains(s, "CONFLICT (")
}

func isHint(s string) bool { return strings.HasPrefix(s, "hint: ") }

// messageLines returns the lines of s that are not blank. Of a line that was
// redrawn with carriage returns, only the last state counts.
func messageLines(s string) []string {
	var lines []string
	for line := range strings.Lines(s) {
		line = strings.TrimRight(line, "\r\n\t ")
		line = line[strings.LastIndexByte(line, '\r')+1:]
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	return lines
}
