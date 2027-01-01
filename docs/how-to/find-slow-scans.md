# How-To: Find Out Why a Scan Is Slow

Stability: Provisional

Goal: See which part of a scan takes the time on your machine, and what to do about it.

## Record a Scan

Start Fossor with the debug log enabled, wait for `Scan complete`, and quit with `q`:

```bash
FOSSOR_DEBUG=1 fossor ~/code
```

If a scan takes too long to wait for, quit anyway. Fossor then writes the summary of what was done so far, with `result=cancelled`.

Discovery does not repeat a fetch made in the last five minutes. To measure fetches, wait that long after the previous scan.

## Read the Summary

Each line in the [debug log](../reference/cli.md#debug-log) has an `event` and the number of its `scan`. Show the summaries of the last scan:

```bash
log="${XDG_CACHE_HOME:-$HOME/.cache}/fossor/debug.log" # macOS: ~/Library/Caches/fossor/debug.log
scan=$(grep -o 'scan=[^ ]* event=scan-start' "$log" | tail -n 1 | cut -d ' ' -f 1)
grep "$scan " "$log" | grep -E 'event=(walk|[a-z]+-summary|scan-end|slowest) '
```

All durations are in milliseconds. Start with `scan-end`: `local_ms` is the time until every row showed its local status, and `total_ms` the time until the last remote refresh ended. Then find the phase that dominates:

| What you see                                                               | Meaning                                     | Go to                                                 |
| -------------------------------------------------------------------------- | ------------------------------------------- | ----------------------------------------------------- |
| In `walk`, `walk_ms` minus `worker_wait_ms` is a large part of `local_ms`   | Finding the repos is slow                   | [The walk](#the-walk-dominates)                       |
| `local_ms` is large, and the walk is not                                   | Reading the status of the repos is slow     | [The local phase](#the-local-phase-dominates)         |
| `total_ms` is much larger than `local_ms`                                  | Fetching is slow                            | [The remote phase](#the-remote-phase-dominates)       |
| In `remote-summary`, `queue_wait_max_ms` is close to `wall_ms`              | Fetches wait for other fetches              | [Queue wait](#queue-wait-dominates)                   |

The phases overlap: status reads start with the first repo found, and fetches with the first status read.

## The Walk Dominates

Compare `dirs` and `files` with `repos` in the `walk` line. Large numbers mean that Fossor looks through many directories and files that belong to no repository, such as downloads, build output or a whole home directory.

- Scan a directory closer to your repos.
- Leave out `-r` if the repos are direct subdirectories.

Few directories but a long walk point to a slow disk or network file system.

## The Local Phase Dominates

The `slowest phase=local` lines name the five slowest repos.

- **A few repos stand out:** they have many files. Run `git -C <repo> status` to compare; `git -C <repo> config core.untrackedCache true` can help.
- **All repos are slow:** the disk is slow, or a virus scanner checks every `git` process. `status_sum_ms` is the total over eight parallel workers.

If `ui_wait_ms` is large, the workers waited for the screen to accept results rather than for Git.

## The Remote Phase Dominates

The `slowest phase=remote` lines name the repos whose fetch took longest. List the fetches that failed or were given up:

```bash
grep "$scan " "$log" | grep 'event=fetch ' | grep -E 'result=(timeout|error|skipped-host)'
```

- **`result=timeout`:** the `host` did not answer. A `fetch_ms` near 30000 is the limit for background fetches. Check your VPN or the server.
- **`result=skipped-host`:** two calls to this host had timed out before, so the fetch was not tried. See [Troubleshooting](../reference/troubleshooting.md#many-repos-show-remote-error-at-once).
- **`result=ok`, but slow:** the network or server is slow. `query_ms` is the extra request for the default branch, made at most once a day per repo.

If `reread_sum_ms` is large, the time goes into reading the status again after each fetch. Large repos cause this, as in the local phase.

Use `--no-fetch` to start without any network access.

## Queue Wait Dominates

Fossor runs 16 fetches at a time. A high `queue_wait_max_ms` means that the last repos waited for earlier ones.

- If some fetches are slow or time out, fix those first; they hold up the rest.
- If all fetches are equally fast, there are simply many repos. Scan a smaller directory.

## See Also

- [Debug log reference](../reference/cli.md#debug-log) — every event and key
- [Troubleshooting](../reference/troubleshooting.md)
- [Architecture](../explanation/architecture.md#discovery-pipeline) — how the phases work together
