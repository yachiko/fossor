package manageview

import (
	"context"
	"errors"
	"fmt"
	"os/exec"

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
	// runsCaptured keeps the TUI on screen and runs Git without a terminal.
	runsCaptured
	// runsInternally involves no Git command that could need a terminal.
	runsInternally
)

func terminal(why string) execution { return execution{runsInTerminal, why} }
func captured(why string) execution { return execution{runsCaptured, why} }
func internal(why string) execution { return execution{runsInternally, why} }

// How the actions outside the registry run.
var (
	discardRun      = captured("rewrites files of the working tree")
	deleteFileRun   = captured("removes files of the working tree")
	stashEntryRun   = captured("changes the working tree and the stash list; stash commits are never signed")
	switchBranchRun = captured("checks out a local branch")
	editBranchRun   = captured("changes local refs only")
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
	return tea.ExecProcess(cmds[0], m.execFinished(action))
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
