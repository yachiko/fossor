# Design Choices & Trade-offs

Stability: Stable (narrative) / Some implementation details Provisional where noted.

Explains *why* Fossor adopts its current patterns and rejects alternatives.

## Stateless, No Config File

**Choice**: No on-disk config. All behavior is driven by CLI flags and environment variables.

- Pros: Install/uninstall is `go install` / `rm`. Two machines with the same flags behave identically. No "where do I put the config file?" question.
- Cons: Persistent preferences (favorite sort order, default `--open-cmd`) must be set in your shell init.
- Mitigation: Environment variables (`FOSSOR_OPEN_CMD`, `FOSSOR_DEBUG`) give a stable, shell-rc-friendly persistence story.
- Future: A config file may appear if persistent UI preferences accumulate — but only when we have at least three of them.

## Shell Out to `git`

**Choice**: Every git operation is `exec.Command("git", …)`. No `go-git` or libgit2 binding.

- Pros: 100% compatibility with the user's installed git. Credential helpers, hooks, SSH config, partial clone, sparse checkout, LFS — all work because they're handled by the real `git` binary.
- Cons: One process spawn per call. Overhead is real on directories with hundreds of repos.
- Mitigations: Discovery parallelizes per-repo. Bulk operations cap concurrency at 8. The Bubble Tea reactor lets the UI stay responsive while git processes run.
- Rejected: `go-git` doesn't implement enough of the git surface (no fetch with credential helpers, no LFS, partial protocol support).

## Interactive Commands Suspend the TUI

**Choice**: Commands that may need the terminal call `tea.ExecProcess` to release it to `git`, then resume. These are the ones that talk to a remote, create a commit or open an editor. All other actions run in the background with their output captured; see [Running actions](architecture.md#running-actions).

- Pros: Users get the full git interactive experience (`git commit -v`, `git rebase -i` with their preferred editor, conflict markers visible in the working tree).
- Cons: The TUI flickers off and back on. Bubble Tea has to redraw from scratch. What `git` printed is gone after that, apart from the errors of merge, rebase and cherry-pick.
- Rejected: Embedding an editor or conflict resolver in the TUI — too much surface to maintain, and worse than the user's editor.

## Inline Commit Editor

**Choice**: `c` opens a one-line in-TUI input for short commit messages, with the staged diff still visible above.

- Pros: Fast path for the 90% of commits that are one short line.
- Cons: No multi-line, no commit template support.
- Mitigation: `C` (capital) hands off to `$EDITOR` for anything more.

## Bubble Tea over a Custom TUI Stack

**Choice**: Bubble Tea + Bubbles + Lip Gloss.

- Pros: Elm-style update loop maps cleanly onto async git operations. Mature components (text input, viewport, table). Active ecosystem.
- Cons: Frequent breaking changes in the v0/v1 era; constrains us to its update-loop discipline.
- Mitigation: Dependabot groups `charmbracelet/*` updates so we move in lockstep, not piecemeal.

## Cobra for Flags

**Choice**: `spf13/cobra` even though Fossor has no subcommands.

- Pros: Free `--version` plumbing, `--help` formatting, future-proofs for adding subcommands.
- Cons: Slight binary-size bloat versus stdlib `flag`.
- Future: If we never grow subcommands, switching to `pflag` directly is a possible cleanup. Low priority.

## Discovery Streams to the UI

**Choice**: Each discovered repo becomes a `tea.Msg` immediately rather than waiting for the full scan to complete.

- Pros: User sees their repos appear in the table as discovery progresses; the TUI never blocks. Indispensable on directories with hundreds of repos.
- Cons: The header status counts shift while you're still on the main screen.
- Mitigation: The status bar shows a spinner + count while discovery runs.

## Bulk Operation Concurrency Capped at 8

**Choice**: Bulk pull/fetch/switch issue at most 8 in-flight git processes.

- Rationale: Beyond ~8, you hit diminishing returns on most networks while consuming file descriptors and producing log spam. Picked empirically.
- Trade-off: Slower than unbounded parallelism on extremely high-bandwidth networks with hundreds of small repos.
- Future: A `--bulk-concurrency` flag could expose this. Not a priority until someone asks.

## Stale-Lock Recovery

**Choice**: Never remove a lock file automatically. `L` in the manage view looks for lock files and removes them after a confirmation. Removals are logged to `~/.cache/fossor/debug.log` when `FOSSOR_DEBUG=1`.

- Rationale: Nothing observable proves that a lock is abandoned. Git closes `index.lock` while a commit editor is open, so neither the file's age nor the absence of a process in `lsof` means it is safe to delete. Only the user knows whether git is still at work.
- Pros: No git command, including background ones, can delete a lock that another git process relies on.
- Cons: A repo with a lock left by a crashed git process stays blocked until the user acts.
- Mitigation: Where the Status tab shows git's own lock error text, a hint names the key. The prompt shows the lock's age and holder check, a lock that `lsof` reports as open is always kept, and so is one that changed since the scan.

Earlier versions removed locks older than 5 seconds with no holder per `lsof`, then retried the command.

## Single Binary, No Plugin System

**Choice**: One static binary. No external scripts or plugins.

- Pros: GoReleaser ships one artifact per platform. No "did you install the plugin?" support tickets.
- Cons: New features need a release.
- Future: If the action grid grows past ~20 entries, a "user-defined actions" YAML may be worth adding.

## Submodule Handling

**Choice**: Detect submodules and label them in the file list, with submodule-aware diffs. Don't recurse into them. Nested repositories that `.gitmodules` does not mention are treated the same way.

- Pros: Users see their submodules. Diffs make sense (don't try to compute the diff of a submodule pointer as if it were a file).
- Cons: No bulk actions across submodules.
- Future: If demand emerges, a `--recursive-submodules` style flag could open the door.

## Trade-offs Summary

| Area                | Decision                                | Primary Benefit                  | Main Trade-off               | Status      |
| ------------------- | --------------------------------------- | -------------------------------- | ---------------------------- | ----------- |
| State               | None on disk (apart from debug log)     | Trivial install/uninstall        | No persistent preferences    | Stable      |
| Git layer           | Shell out to `git`                      | Full compatibility               | Process overhead             | Stable      |
| Interactive ops     | Suspend & hand off                      | Full git experience              | TUI redraw cost              | Stable      |
| Commit UX           | Inline editor for short, `$EDITOR` for long | Fast common path             | Two keybinds, two flows      | Stable      |
| TUI framework       | Bubble Tea                              | Mature reactor model             | Breaking changes occasional  | Stable      |
| CLI framework       | Cobra                                   | Free `--version` / `--help`      | Binary-size cost             | Stable      |
| Discovery           | Streaming via channel                   | Live feedback                    | More UI churn                | Stable      |
| Bulk parallelism    | Capped at 8                             | Predictable on big trees         | Slower on huge networks      | Provisional |
| Stale-lock recovery | Explicit `L` action with confirmation    | Never deletes a lock unasked     | User must act after a git crash | Stable    |

## Rejected Alternatives

| Alternative                              | Reason Rejected                                                | Revisit Trigger                                                      |
| ---------------------------------------- | -------------------------------------------------------------- | -------------------------------------------------------------------- |
| `go-git` instead of shelling out         | Missing protocol/credential/LFS coverage                       | If `go-git` reaches parity with credential helpers                   |
| Plugin/extension system                  | Significant maintenance for unclear demand                     | When the action grid grows past ~20 entries                          |
| Persistent config file                   | Premature for the current preference surface                   | When ≥3 persistent UI preferences accumulate                         |
| Embedded merge-conflict resolver         | Worse than the user's editor; large surface                    | Probably never                                                       |
| Cross-repo "supercommit"                 | Encourages bad cross-repo coupling; surprising semantics       | When users credibly request it with concrete use cases               |

## See Also

- [Architecture overview](architecture.md)
- [CLI reference](../reference/cli.md)
- [Bulk operations how-to](../how-to/bulk-operations.md)
