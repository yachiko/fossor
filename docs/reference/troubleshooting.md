# Troubleshooting

Stability: Stable

Diagnostics and recovery for the most common failure modes.

## Git Reports That a Lock File Exists

A git process that crashed can leave a `*.lock` file behind. Until it is gone, git commands that need the lock fail with errors such as `Unable to create '….lock': File exists` or `Another git process seems to be running`. Fossor does not remove lock files on its own.

To remove them:

1. Make sure no git command is running in the repo, including a commit or rebase waiting in an editor.
2. Open the repo in the manage view and press `L` in the Status tab. This also works when the repo is in an error state or not verified yet.
3. Check the prompt, then press `y` to remove the locks. Any other key cancels.

The prompt shows the number of locks, the age of the youngest one, and the result of the holder check:

| Prompt text           | Meaning                                                                  |
| --------------------- | ------------------------------------------------------------------------ |
| `no live holder`      | `lsof` found no process with a lock open. Git may still be using it, for example while a commit editor is open. |
| `N in use (kept)`     | A process has `N` of the locks open. They are not removed.               |
| `cannot check holder` | The check was not possible for at least one lock, usually because `lsof` is not installed. |

Just before removal, Fossor checks each lock again and skips it if a process has it open or if it changed since the scan. The result line says what was removed, what was skipped, and why.

The lock files Fossor looks for, in the repo's git directory and, for a linked worktree, also in the common git directory:

- `index.lock`
- `HEAD.lock`
- `packed-refs.lock`
- `config.lock`
- `shallow.lock`
- `*.lock` under `refs/`, at any depth

Names in the prompt are relative to the common git directory, so a linked worktree's own index lock appears as `worktrees/<name>/index.lock`, and `index.lock` is the one of the primary worktree.

To keep a record of removals, enable debug logging:

```bash
FOSSOR_DEBUG=1 fossor ~/code
```

Each removed lock is appended to `~/.cache/fossor/debug.log` with the repo path, lock file, and age at removal. Scans, skipped locks, and lock errors are not logged.

## An Action Failed

The result line of the manage view shows what `git` said, up to 4 lines; `(+N lines)` means there was more. To read all of it, run the command in the repo yourself.

When loading something fails instead, a list or diff shows the error in its place, also up to 4 lines. What has no place of its own (the repository's state, its remote, the staged diff of the commit editor, the search for lock files) is reported on the status line for 3 seconds, in the line that explains it best. If there were more lines, all of them go to the result line, unless that shows a failed action.

When it says only `exit status N`, the action had the terminal and `git` printed the reason there. This applies to pull, push, fetch, submodule update, commit and `rebase -i`.

`discard <file>: restoring … would overwrite …; nothing was done` means that another file or directory now has the place of the file or of one of its parent directories. Fossor does not delete it. Move it away, then discard again. The same message appears when a file was renamed into a directory with its old name, as in `a` to `a/b`; undo such a rename in a terminal.

## The Status Bar Keeps Saying `running …`

The action is still running, usually because of a hook or a filter such as Git LFS, or because a pull is waiting for a background fetch of the same repository. Keys for other actions are ignored until it ends. You can leave the manage view: a local action continues, and a waiting pull is cancelled. Each local `git` command is stopped after 10 minutes, and quitting Fossor stops it immediately, which can leave the change half applied.

Local actions cannot prompt. If switching a branch downloads content that needs credentials, as with Git LFS or a partial clone, set up a credential helper or SSH agent, or run the command in a terminal.

## `fossor: command not found` After `go install`

`go install` puts binaries in `$(go env GOBIN)`, which defaults to `~/go/bin`. Ensure that directory is on your `PATH`:

```bash
export PATH="$(go env GOBIN):$PATH"
# or
export PATH="$HOME/go/bin:$PATH"
```

## `fossor --version` Reports `dev`

A version of `dev` means neither the build-time `-ldflags` injection nor `debug.ReadBuildInfo()` returned a usable version. Possible causes:

- Built via plain `go build` from a working tree without `-ldflags`. Use `make build` instead.
- Installed via `go install <module>@<commit-without-a-tag>` long enough ago that the Go proxy returned a generic version. Re-install with `@latest` once the proxy refreshes.

## `--version` Lags After a New Tag

`go install github.com/yachiko/fossor@latest` may resolve to the previous tag for up to an hour after a new tag is pushed — the Go module proxy lazily updates its `@latest` index. Pin the version explicitly to bypass the cache:

```bash
go install github.com/yachiko/fossor@v0.1.2
```

## The Manage View Action Suspended the TUI and Didn't Come Back

This happens when Fossor hands off to `git` for a command that may need the terminal (remotes, commits, merge, rebase). Either:

- The git command is still waiting for your input — finish or abort it.
- `$EDITOR` is misconfigured. Try `EDITOR=vi fossor ~/code` and retry.
- If you accidentally backgrounded the foreground git process (`Ctrl+Z`), bring it back with `fg`.

If all else fails, `Ctrl+C` will exit the suspended git command, then Fossor will redraw.

## Permission Denied on `git fetch`

Fossor doesn't manage credentials — it inherits your environment. Confirm your credentials work outside the TUI:

```bash
git -C <repo> fetch
```

Fix the underlying credential issue (SSH key, credential helper, `$GIT_ASKPASS`, etc.) and the TUI will pick it up on the next run or refresh.

## Bulk Pull Is Slow

By design, bulk operations cap concurrency at 8 in-flight git processes. On directories with hundreds of repos, this is a deliberate trade-off — higher concurrency hits diminishing returns and saturates file descriptors / network. If a small subset is the bottleneck, filter (`t`) before triggering `P`.

## A Diff Ends With a Truncation Notice

Diff previews in the manage view (changed files, staged changes, stashes) stop after 20,000 lines or 2 MiB, whichever comes first, and lines longer than 4 KiB are cut. The last line of the preview says which limit applied. Only the preview is affected: actions such as commit and stash still cover everything. To read the whole diff, run Git directly:

```bash
git -C <repo> diff HEAD -- <file>
```

## Colors Look Off / Status Column Invisible

Fossor uses `lipgloss` color defaults. On terminals with custom palettes, `Up to date` (green) and `Behind` / `Dirty` (yellow) may render differently. Check that your `$TERM` is set to a 256-color value (`xterm-256color`, `screen-256color`, …):

```bash
echo $TERM
```

## See Also

- [CLI reference](cli.md) (for env vars including `FOSSOR_DEBUG`)
- [Status states reference](status-states.md)
- [Architecture explanation](../explanation/architecture.md)
