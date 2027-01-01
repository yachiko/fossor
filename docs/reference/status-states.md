# Repository Status States

Stability: Stable

The `Status` column on the main screen summarizes each repo into one of the states below. Each state has a color and a precedence in the status filter cycle.

## States

| State         | Color   | Meaning                                                                                       |
| ------------- | ------- | --------------------------------------------------------------------------------------------- |
| `Up to date`  | Green   | On the default branch, no ahead/behind versus remote, no uncommitted changes.                 |
| `Ahead`       | Blue    | On the default branch, has local commits not yet pushed.                                      |
| `Behind`      | Yellow  | On the default branch, has remote commits not yet pulled.                                     |
| `Dirty`       | Yellow  | On the default branch, has uncommitted changes (staged, unstaged, or untracked).              |
| `Diverged`    | Yellow  | On the default branch, both ahead **and** behind the remote.                                  |
| `Non-default` | Red     | Currently checked out to a branch that isn't the default. Overrides any other state.          |
| `Error`       | Red     | Discovery failed (e.g. corrupted `.git`, permission denied). Inspect with `FOSSOR_DEBUG=1`.   |
| `…` (dots)    | Muted   | Discovery is still in progress for this repo.                                                 |
| `stale`       | Muted   | A row restored from the discovery cache that has not been read yet (usually a fraction of a second). Not counted or filterable, and locked, see [below](#what-each-state-permits). |
| `remote error` | Red | Local state was read, but the latest fetch or pull failed, so `Ahead` / `Behind` may be outdated. Select the row to see the reason in the status bar. Local work stays available. Counted and filtered as `Error`. |

While a repository's discovery fetch is still running, its whole row is dimmed while still showing its live status and status colour: local state (branch, changes, non-default) is current, and only Ahead / Behind may change once the fetch lands. Such rows are counted, filterable and fully actionable, including in the manage view and bulk operations; pull, fetch and push perform their own network round-trip and take priority over the pending discovery fetch.

Acting on a repository during the scan does not leave its row dimmed:

- If your pull, fetch or push displaced the discovery fetch of a repository or its sibling worktrees, each displaced fetch runs once your operation is over. It is dropped for a row that your own pull or fetch has already updated.
- If the discovery fetch ran but you changed the checkout in the meantime, the row keeps the newer local state, takes over the confirmed default branch, and is read again so that Ahead / Behind match the fetched refs.
- When both your pull or fetch and a discovery fetch ran, the later one decides whether the row is a `remote error`.

The scan counts as complete only when no row is waiting for such a follow-up.

## What Each State Permits

Only rows that the current scan has not read yet are locked. A failed fetch never locks a repo.

| Row                                | `d` / `D` | `P` / `F` | Manage view                  |
| ---------------------------------- | --------- | --------- | ---------------------------- |
| `stale`                            | Skipped   | Skipped   | Locked except pull and fetch |
| Dimmed (discovery fetch pending)   | Yes       | Yes       | Fully usable                 |
| `remote error`                     | Yes       | Yes       | Fully usable                 |
| Any other                          | Yes       | Yes       | Fully usable                 |

A manage view opened on a `stale` row unlocks as soon as the row has been read. It does not show whether the row is a `remote error`; the main screen does.

**Warning:** Local actions use the remote-tracking refs of the last successful fetch. See [Delete a Branch](../how-to/manage-stashes-and-branches.md#delete-a-branch) for the one action where this can matter.

## Reason for a `remote error`

While a `remote error` row is selected on the main screen, the message line of the status bar shows why its latest pull or fetch failed, e.g. `api: Could not resolve host: example.org`.

- The reason is the one line of Git's output that explains the failure best. Labels such as `fatal:` are removed, and credentials, such as those in URLs, are replaced with `***`.
- A newer failure replaces the reason; a successful pull or fetch removes it together with the state.
- The 30-second auto-refresh of the selected row counts as a fetch here: it sets or clears the state and its reason without showing a message. With `--no-fetch` it still fetches, but leaves the state alone.
- Operation results and other temporary messages hide the reason until they clear.
- Progress and success messages do not replace a temporary error message until it clears or you press a key; only the latest of them is then shown. The key press itself does not remove the error. A newer error replaces it at once.
- While a scan is running, its progress comes first and the reason follows on the same line, cut with `…` if the terminal is too narrow for both.
- After a pull or fetch failed in the manage view, the main screen shows only `remote operation failed (no reason given)`. Press `f` on the main screen to see the reason.

## Precedence

When multiple conditions apply, the higher-precedence state wins. From most → least urgent:

1. `Error`
2. `Non-default`
3. `Diverged`
4. `Behind`
5. `Ahead`
6. `Dirty`
7. `Up to date`

This ordering drives the header summary line on the main screen and the `t` filter cycle order.

## How the Status Is Computed

- **Branch, ahead / behind, changes**: one `git status --porcelain=v2 --branch`; ahead / behind compare against the branch's upstream.
- **Default branch detection**: from `refs/remotes/origin/HEAD`; falls back to `main`, then `master`. After a successful fetch, discovery confirms it with `git ls-remote --symref origin HEAD` at most once every 24 hours. Later refreshes keep the confirmed branch instead of detecting it locally again.

If `--no-fetch` is passed, remote refs are not refreshed before this computation; `Ahead` / `Behind` will reflect the last fetch.

## Status Filter

Press `t` on the main screen to cycle through the filter. The filter only includes verified states that have at least one matching repo, plus `All` at the end. Bulk actions operate on rows in the filtered view, not the entire directory: `P` and `F` on every row except `stale` ones, `D` on those of them that are not on their default branch.

## See Also

- [Keybindings reference](keybindings.md)
- [Bulk operations how-to](../how-to/bulk-operations.md)
- [Architecture explanation](../explanation/architecture.md)
