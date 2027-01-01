# CLI Reference

Stability: Stable

Authoritative reference for the `fossor` command, its arguments, flags, and environment variables.

## Synopsis

```
fossor [path] [flags]
```

## Argument

| Name   | Default                | Description                                              |
| ------ | ---------------------- | -------------------------------------------------------- |
| `path` | current directory      | Directory containing git repositories to scan. May be a symbolic link; see [Symbolic Links](#symbolic-links). |

If `path` doesn't exist or isn't a directory, Fossor exits with a non-zero status and a message.

## Flags

| Flag                       | Default | Description                                                                                                                                             |
| -------------------------- | ------- | ------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `-r`, `--recursive`        | `false` | Recursively scan for git repositories under `path`, without looking inside the ones found. Without this, only direct subdirectories are checked. See [Recursive Scan](#recursive-scan). |
| `--no-fetch`               | `false` | Skip `git fetch` during discovery. Ahead / behind counts and the cached remote default branch reflect locally cached data. Without this, repos that discovery fetched in the last five minutes are still not fetched again. |
| `--no-auto-refresh`        | `false` | Disable the 30-second background refresh of the highlighted repo on the main screen.                                                                     |
| `--open-cmd <cmd>`         | unset   | Command used to open the selected repo (`o` key on main screen). Falls back to `$FOSSOR_OPEN_CMD` when empty. Hidden from `--help` when neither is set.  |
| `--version`                | —       | Print the version and exit. Source: `-ldflags` injection at build time, then `debug.ReadBuildInfo()` fallback for `go install`-built binaries.           |
| `-h`, `--help`             | —       | Print help and exit.                                                                                                                                     |

## Recursive Scan

With `--recursive`, Fossor walks the directories under `path` and stops at each repository it finds:

- A directory counts as a repository if it contains a `.git` directory with a `HEAD` and objects, or a `.git` file that points to a Git directory. Fossor does not look inside it.
- An empty or incomplete `.git` directory, a `.git` file whose target is missing and a symlinked `.git` do not count. Such a directory is searched like any other.
- Clones and linked worktrees located inside another repository are not listed. Linked worktrees located next to their repository are.
- `path` itself is exempt. If it is a repository, it is listed and the directories below it are still scanned.
- Submodules are never listed.

No flag changes these rules. To list repositories inside another repository, see [Troubleshooting](troubleshooting.md#a-repo-inside-another-repo-is-not-listed-with--r).

## Symbolic Links

These rules apply with and without `--recursive`:

- If `path` is a symbolic link to a directory, that directory is scanned. The table shows the paths as you gave them, not the link's target.
- Symlinked directories below `path` are not followed, because they can lead out of the tree or back into it. To list such a repo, scan the directory that contains it.

## Environment Variables

| Variable             | Effect                                                                                                              |
| -------------------- | ------------------------------------------------------------------------------------------------------------------- |
| `FOSSOR_OPEN_CMD`    | Fallback for `--open-cmd` when the flag is unset. See [open-in-editor how-to](../how-to/open-in-editor.md).         |
| `FOSSOR_DEBUG`       | When set to `1`, records scan timings and lock recoveries in the [debug log](#debug-log). Other values have no effect. |
| `XDG_CACHE_HOME`     | On Linux, the absolute path below which Fossor keeps its [cache](#cache). Default: `~/.cache`.                       |
| `EDITOR`             | Used by `C` (commit via editor) and `B` (interactive rebase) when Fossor suspends the TUI and hands off to `git`.   |
| `PATH`               | Must contain the `git` binary.                                                                                       |

## Cache

Fossor remembers the rows of each scan, so that the next scan of the same directory shows them at once. They are replaced as the repos are read again. The [debug log](#debug-log) is kept in the same place.

| Platform | Cache directory                                                                 |
| -------- | ------------------------------------------------------------------------------- |
| Linux    | `$XDG_CACHE_HOME/fossor`, or `~/.cache/fossor` if that variable is not an absolute path |
| macOS    | `~/Library/Caches/fossor`                                                       |
| Windows  | `%LocalAppData%\fossor`                                                         |

- `scans/` holds one file per scanned directory and mode (with or without `--recursive`). It contains what the table shows, the location of each repo's Git directory, and when its remote was last contacted. Only you can read it.
- Different spellings of a directory, such as a relative path or a symbolic link to it, share one file.
- Several Fossor processes can use the cache at the same time. If they scan the same directory, the last one to save wins.
- To clear the cache, quit Fossor and delete the directory. The next start shows no rows until the repos are read, and fetches all of them.

Each time Fossor first saves a scan after starting, it removes the files of:

- directories not scanned for 180 days
- directories that no longer exist and were not scanned for 30 days; they may be on a drive that is not connected
- the least recently scanned directories beyond 50

The directory being scanned is never removed. Files written by a newer version of Fossor are neither changed nor removed.

Earlier versions used `~/.cache/fossor` on every platform and kept all scans in `repositories.json`. Fossor moves these files to the cache directory when it starts, and splits and deletes `repositories.json` when it first saves a scan.

## Debug Log

`FOSSOR_DEBUG=1` appends to `debug.log` in the [cache directory](#cache), on Linux `~/.cache/fossor/debug.log`. Only you can read the file. At start-up, a log larger than 5 MiB is renamed to `debug.log.1`, replacing the previous one.

Each scan adds one line per item, in the form `<time> scan=<id> event=<event> <key>=<value> …`. Lines appear when the local phase ends, when the scan ends and when Fossor quits.

| Event            | Written for             | Keys                                                                                                          |
| ---------------- | ----------------------- | ------------------------------------------------------------------------------------------------------------- |
| `scan-start`     | the scan                | `root`, `recursive`, `fetch`, `cached_rows`, `local_workers`, `fetch_workers`, `git_version`                  |
| `walk`           | the search for repos    | `walk_ms`, `worker_wait_ms`, `dirs`, `files`, `repos`                                                         |
| `repo`           | each repo found         | `path`, `result`, `status_ms`, `git_processes`                                                                |
| `local-summary`  | the local phase         | `wall_ms`, `status_sum_ms`, `ui_wait_ms`, `repos`, `rejected`, `failed`                                       |
| `fetch`          | each group of checkouts that shares a fetch | `path`, `remote`, `host`, `members`, `result`, `queue_wait_ms`, `fetch_ms`, `query_ms`    |
| `remote-summary` | the remote phase        | `wall_ms`, `fetch_sum_ms`, `query_sum_ms`, `queue_wait_max_ms`, `reread_sum_ms`, `ui_wait_ms`, `rereads`, `groups`, `fetched`, `failed`, `skipped_fresh`, `skipped_host`, `no_remote`, `superseded`, `cancelled` |
| `slowest`        | up to five repos per phase | `phase`, `rank`, `took_ms`, `path`                                                                         |
| `scan-end`       | the scan                | `result`, `local_ms`, `total_ms`                                                                              |

- Keys ending in `_ms` are durations in milliseconds. Those ending in `_sum_ms`, and `ui_wait_ms`, add up parallel work, so they can exceed `wall_ms`.
- `worker_wait_ms` is the part of `walk_ms` spent waiting for a free status worker. `ui_wait_ms` is the time workers waited for the screen to accept a result.
- In `fetch`, `path` is the checkout that fetched for its group, and `query_ms` the request for the remote's default branch. Keys that do not apply, such as `host` for a local remote or `fetch_ms` without a fetch, are left out.
- The `result` of a `repo` is `ok`, `rejected` (not listed, such as a submodule), `error` or `cancelled`.
- The `result` of a `fetch` is `ok`, `timeout`, `error`, `skipped-fresh` (fetched in the last five minutes), `skipped-host` (the host did not respond before), `no-remote`, `superseded` (by an action of yours) or `cancelled`. In `remote-summary`, `failed` counts both `timeout` and `error`.
- Values with spaces or quotes are written as quoted strings. Control characters are replaced by `?`.

The log contains paths, remote names and host names, but no remote URLs, credentials, error messages, file contents, commit messages or author names. A URL used in place of a remote name appears as `(url)`.

To interpret a log, see [Find out why a scan is slow](../how-to/find-slow-scans.md).

## Exit Codes

| Code | Meaning                                            |
| ---- | -------------------------------------------------- |
| 0    | Normal termination (`q` or `Ctrl+C`).              |
| 1    | Startup error (bad path, missing `git`, etc.).     |

## Examples

```bash
# Scan the current directory.
fossor

# Scan a specific directory, skip the initial fetch.
fossor ~/code --no-fetch

# Recursive scan of an org tree, no background refresh.
fossor ~/work --recursive --no-auto-refresh

# Open repos in VS Code with `o`.
fossor ~/code --open-cmd code

# Same, via env var.
FOSSOR_OPEN_CMD=cursor fossor ~/code

# Print the version.
fossor --version
```

## See Also

- [Keybindings reference](keybindings.md)
- [Status states reference](status-states.md)
- [Troubleshooting reference](troubleshooting.md)
- [Open-in-editor how-to](../how-to/open-in-editor.md)
- [Find out why a scan is slow](../how-to/find-slow-scans.md)
