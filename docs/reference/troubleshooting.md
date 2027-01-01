# Troubleshooting

Stability: Stable

Diagnostics and recovery for the most common failure modes.

## A Repo Is Stuck on `…`

A repo whose status stays at `…` (loading) usually has a stale `.git/*.lock` file from a crashed git process.

Fossor auto-recovers locks that are:

1. Older than 5 seconds (`staleLockThreshold` in `internal/git/git.go`).
2. Not held by any live process per `lsof`. If `lsof` isn't on `PATH`, this check is skipped and the lock is removed based on mtime alone.

The lock files Fossor will consider:

- `.git/index.lock`
- `.git/HEAD.lock`
- `.git/config.lock`
- `.git/packed-refs.lock`
- `.git/shallow.lock`

If a repo *still* stays stuck after a refresh, enable debug logging:

```bash
FOSSOR_DEBUG=1 fossor ~/code
```

Recoveries are appended to the [debug log](cli.md#debug-log), on Linux `~/.cache/fossor/debug.log`, with the repo path, lock file, and age at removal. Inspect that file to see what happened.

## `fossor: ignoring GIT_DIR … from the environment`

Fossor was started with variables that tie Git to one repository. Git sets them for hooks, `git rebase --exec` and `!` aliases, and some dotfiles setups export them in the shell. Fossor removes them from the Git commands it runs and from the program started by `--open-cmd`, because every row would otherwise show, and every action change, that one repository.

The message is informational. To avoid it, unset the named variables before starting Fossor:

```bash
env -u GIT_DIR -u GIT_WORK_TREE fossor ~/code
```

## A Repo Inside Another Repo Is Not Listed With `-r`

A recursive scan does not look inside the repositories it finds, so clones and linked worktrees located inside another repository are not listed. Run Fossor on the outer repository directly; the directory you pass is always scanned, even if it is a repository:

```bash
fossor ~/code/app -r
```

An empty or dangling `.git` left in a plain directory doesn't hide the repos below it. A `.git` directory that still has its `HEAD` and objects does, even if Git rejects it because it is damaged otherwise. Remove or repair it.

Submodules are never listed. See the [CLI reference](cli.md#recursive-scan) for the exact rules.

## Starting Is Slow

Fossor can record where a scan spends its time: `FOSSOR_DEBUG=1 fossor ~/code`. See [Find out why a scan is slow](../how-to/find-slow-scans.md) for how to read the result.

## Ahead / Behind Looks Out of Date Right After Starting

Discovery does not repeat a fetch it made less than five minutes ago, so commits pushed to the remote since then are not shown yet. Press `f` to fetch the selected repo or `F` to fetch all of them. See [Design choices](../explanation/design-choices.md#recent-fetches-are-not-repeated) for the reasoning.

## Many Repos Show `remote error` at Once

Their host probably did not respond: a VPN is down, a server is off, or a firewall drops the packets. A scan gives each fetch 30 seconds. Once two calls to the same host have timed out without a success in between, it skips the fetches still queued for that host ("host did not respond, fetch skipped") and marks those rows `remote error` too. Repos on other hosts are still fetched.

A skipped repo has nothing wrong with it; only its `Ahead` / `Behind` may be out of date. Once the host is reachable again, press `f` to fetch the selected repo or `F` to fetch all of them. These fetches are always attempted and have no time limit. The next scan starts afresh as well.

Errors that come back quickly, such as a failed login or a missing repository, never cause other repos to be skipped.

A large fetch can also hit the 30-second limit on a working host. Fetch that repo once with `f`.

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

This happens when Fossor hands off to `git` for an interactive command (`C`, `B`, merge conflicts). Either:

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

## Colors Look Off / Status Column Invisible

Fossor uses `lipgloss` color defaults. On terminals with custom palettes, `Up to date` (green) and `Behind` / `Dirty` (yellow) may render differently. Check that your `$TERM` is set to a 256-color value (`xterm-256color`, `screen-256color`, …):

```bash
echo $TERM
```

## See Also

- [CLI reference](cli.md) (for env vars including `FOSSOR_DEBUG`)
- [Find out why a scan is slow](../how-to/find-slow-scans.md)
- [Status states reference](status-states.md)
- [Architecture explanation](../explanation/architecture.md)
