package manageview

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/yachiko/fossor/internal/git"
	"github.com/yachiko/fossor/internal/ui/common"
)

// execution says how an action runs, and why. Every action has to state it: the
// zero value is invalid.
type execution struct {
	mode executionMode
	why  string
}

type executionMode int

const (
	unclassified executionMode = iota
	// runsInTerminal suspends the TUI and hands the terminal to Git.
	runsInTerminal
	// runsInTerminalKeepingErrors also copies Git's own error lines from stderr,
	// which is then no terminal: see gitMessages.
	runsInTerminalKeepingErrors
	// runsCaptured keeps the TUI on screen and runs Git without a terminal.
	runsCaptured
	// runsInternally involves no Git command that could need a terminal.
	runsInternally
)

func terminal(why string) execution { return execution{runsInTerminal, why} }
func terminalKeepingErrors(why string) execution {
	return execution{runsInTerminalKeepingErrors, why}
}
func captured(why string) execution { return execution{runsCaptured, why} }
func internal(why string) execution { return execution{runsInternally, why} }

// How the actions outside the registry run.
var (
	discardRun      = captured("rewrites files of the working tree")
	deleteFileRun   = captured("removes files of the working tree")
	stashEntryRun   = captured("changes the working tree and the stash list; stash commits are never signed")
	switchBranchRun = captured("checks out a local branch")
	editBranchRun   = captured("changes local refs only")
	// Hooks get Git's stderr as both their stdout and their stderr, so copying it
	// would take the terminal away from hooks that talk to the user.
	inlineCommitRun = terminal("commit hooks may talk to the user, and signing may ask for a passphrase")
)

// One action runs at a time per view. Until its result is in, keys for other
// actions are ignored rather than queued: they would act on a selection the user
// made before the lists were reloaded. Moving around and leaving still work.
//
// Local actions do not go through the OperationCoordinator. It orders fetches
// and pulls of worktrees that share a git dir, which can take minutes, and
// staging a file must not wait for that. Where they do collide, Git's own locks
// make one of them fail with a message.

// start runs the command of an action as run demands. Several commands are one
// action: it ends at the first that fails. Only captured actions have several.
func (m *Model) start(action string, run execution, cmds ...*exec.Cmd) tea.Cmd {
	if run.mode == runsCaptured {
		g := m.Git
		return m.capture(action, func(ctx context.Context) (string, error) { return runSteps(ctx, g, cmds) })
	}
	if m.running != "" {
		return nil
	}
	m.running = action
	return handOver(run, cmds[0], m.execFinished(action))
}

// handOver gives cmd the terminal until it ends.
func handOver(run execution, cmd *exec.Cmd, finished func(error) tea.Msg) tea.Cmd {
	if run.mode != runsInTerminalKeepingErrors {
		return tea.ExecProcess(cmd, finished)
	}
	var messages gitMessages
	cmd.Stderr = io.MultiWriter(os.Stderr, &messages)
	// Do not wait for background processes that inherited stderr.
	cmd.WaitDelay = time.Second
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		if errors.Is(err, exec.ErrWaitDelay) {
			err = nil // returned only when Git itself succeeded
		}
		if text := messages.String(); err != nil && text != "" {
			err = &git.CommandError{Message: text, Err: err}
		}
		return finished(err)
	})
}

// capture runs an action in the background. Closing the view does not stop it,
// because a change applied halfway is worse than one that lands late. The result
// then goes to whatever shows the repository by that time.
func (m *Model) capture(action string, run func(context.Context) (summary string, err error)) tea.Cmd {
	if m.running != "" {
		return nil
	}
	m.running = action
	g, repo, session := m.Git, m.Repo, m.sessionID
	view, ctx := m.ctx, m.actionCtx
	return func() tea.Msg {
		summary, err := run(ctx)
		finished := execFinishedMsg{action: action, summary: summary, err: err, session: session, path: repo.Path}
		if view.Err() == nil {
			return finished
		}
		return tea.BatchMsg{
			func() tea.Msg { return finished },
			func() tea.Msg {
				updated, err := g.GetRepoInfo(ctx, repo.Path)
				if err != nil {
					return nil
				}
				return common.RepoUpdatedMsg{Repo: updated, Source: common.RepoUpdateUserAction}
			},
			func() tea.Msg {
				if err == nil {
					return nil
				}
				if lines, _ := git.ErrorLines(err, 1); len(lines) > 0 {
					err = errors.New(lines[0])
				}
				return common.OperationResultMsg{RepoName: repo.Name, Op: action, Err: err}
			},
		}
	}
}

// runSteps runs the commands in order and stops at the first that fails.
func runSteps(ctx context.Context, g git.Git, cmds []*exec.Cmd) (summary string, err error) {
	for i, cmd := range cmds {
		path, args := gitArgs(cmd)
		out, err := g.RunLocal(ctx, path, args...)
		if err != nil {
			if len(cmds) > 1 {
				err = fmt.Errorf("step %d of %d, git %s: %w", i+1, len(cmds), args[0], err)
			}
			return "", err
		}
		if summary == "" {
			summary = out.Summary()
		}
	}
	return summary, nil
}

// gitArgs takes apart a command made by git.Command: git -C <path> <args>.
func gitArgs(cmd *exec.Cmd) (path string, args []string) {
	return cmd.Args[2], cmd.Args[3:]
}

// gitMessages keeps the lines Git itself writes to explain a failure and drops
// everything else unread. Hooks and editors share the stream, and what they
// print may include what the user types.
type gitMessages struct {
	kept     []string
	line     []byte
	skipping bool // the current line is not one of Git's
}

var gitMessagePrefixes = []string{"error: ", "fatal: ", "hint: ", "merge: "}

const (
	maxGitMessages    = 32
	maxGitMessageSize = 4 << 10
)

func (w *gitMessages) Write(p []byte) (int, error) {
	for _, c := range p {
		switch {
		case c == '\n' || c == '\r':
			w.endLine()
		case w.skipping || len(w.line) == maxGitMessageSize:
		default:
			w.line = append(w.line, c)
			if !startsLikeGitMessage(w.line) {
				w.skipping = true
				w.line = w.line[:0]
			}
		}
	}
	return len(p), nil
}

func (w *gitMessages) endLine() {
	complete := slices.ContainsFunc(gitMessagePrefixes, func(prefix string) bool {
		return strings.HasPrefix(string(w.line), prefix)
	})
	if complete && len(w.kept) < maxGitMessages {
		w.kept = append(w.kept, string(w.line))
	}
	w.line = w.line[:0]
	w.skipping = false
}

func (w *gitMessages) String() string {
	w.endLine()
	return strings.Join(w.kept, "\n")
}

// startsLikeGitMessage reports whether line begins with a prefix, or may still
// turn out to.
func startsLikeGitMessage(line []byte) bool {
	for _, prefix := range gitMessagePrefixes {
		n := min(len(line), len(prefix))
		if bytes.Equal(line[:n], []byte(prefix)[:n]) {
			return true
		}
	}
	return false
}
