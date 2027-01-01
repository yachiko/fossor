# Architecture Overview

Stability: Stable

High-level flow (happy path):

1. `cmd.Execute()` resolves the root directory and constructs the `ui.App` Bubble Tea model.
2. `App.Init()` starts the discovery pipeline in a goroutine, kicks the spinner, and (unless `--no-auto-refresh`) schedules the 30-second refresh tick.
3. Discovery walks the selected directory, streams each `.git` candidate to local status workers as it is found, excludes submodules, and streams `RepoDiscoveredMsg` back through a Bubble Tea command.
4. Each message lands in `App.Update`, which forwards to `mainscreen.UpdateRepo` to grow the table live.
5. The user navigates with the keybindings; pressing `Enter` constructs a `manageview.Model` and switches screens.
6. The manage view loads commits / stash / branches lazily as tabs are entered, and renders the Status tab from `git status --porcelain` + `git diff` output.
7. Actions that need terminal access (commit editor, `rebase -i`, conflict resolution) suspend the TUI via `tea.ExecProcess` and hand the terminal to `git`.

## Components

| Component                    | File(s)                                | Responsibility                                                                              |
| ---------------------------- | -------------------------------------- | ------------------------------------------------------------------------------------------- |
| Root command                 | `cmd/root.go`                          | Cobra wiring, flag definitions, root-dir validation, `--version`.                            |
| App model                    | `internal/ui/app.go`                   | Top-level Bubble Tea model. Switches between main screen and manage view. Owns discovery.    |
| Main screen                  | `internal/ui/mainscreen/`              | Checkout table, worktree-family grouping, sort/filter, status counts, bulk actions.          |
| Manage view                  | `internal/ui/manageview/`              | Four-tab per-repo workspace. Action registry, inline commit editor.                          |
| Common UI                    | `internal/ui/common/`                  | Theme colors, shared messages, key constants.                                                 |
| Status bar                   | `internal/ui/components/statusbar.go`  | Reusable bottom-of-screen help/status line.                                                  |
| Git layer                    | `internal/git/`                        | Wraps the `git` CLI behind a `Git` interface. Discovery, status, log, fetch/pull/push.       |

## Update / View Cycle

Fossor follows the Elm-architecture pattern that Bubble Tea encodes:

- `Init() tea.Cmd` — kick off async work at startup (`startDiscovery`, spinner tick, refresh tick).
- `Update(msg tea.Msg) (tea.Model, tea.Cmd)` — pure transition: take a message, mutate model, optionally return a new command.
- `View() string` — render the current model to a string.

Cross-screen state flows through messages in `internal/ui/common/messages.go`:

- `RepoDiscoveredMsg` — one repo's initial info is in.
- `DiscoveryCompleteMsg` — channel closed; scan done.
- `RepoUpdatedMsg` — a repo's state changed (post-refresh or post-action).
- `SwitchToManageMsg` / `SwitchToMainMsg` — screen transitions.
- `OperationResultMsg` / `BulkOperationTickMsg` — bulk action progress.
- `StatusMsg` / `StatusClearMsg` / `RefreshTickMsg` — status bar / periodic refresh plumbing.

## Discovery Pipeline

`internal/git/discovery.go`:

```
Walk directory ──► local status workers (8) ──► channel ──► tea.Msg
  (filesystem only)          │
                             └──► fetch workers (16) ──► channel ──► tea.Msg
```

The walk inspects only the filesystem; a `.git` directory, or a pointer file whose target exists, marks a candidate, which is handed to a worker immediately. An empty or dangling `.git` marks none: Git would reject the directory, or answer for a repository above it, and a recursive walk would miss the repositories below. A directory without `.git` costs one `lstat`. A recursive walk tests each directory for `.git` before reading it and does not enter the repositories it finds; only the selected directory is walked even if it is a repository ([rationale](design-choices.md#recursive-scan-stops-at-repositories)).

Each local worker calls `Git.GetRepoInfo`, which runs:

- `git rev-parse --is-inside-work-tree --path-format=absolute --git-dir --git-common-dir --show-superproject-working-tree` (validation, submodule rejection and worktree identity in one process)
- `git status --porcelain=v2 --branch` (branch, ahead/behind, changes)
- Default branch from the loose `refs/remotes/origin/HEAD` file, falling back to a single `git for-each-ref` query

Unless `--no-fetch` is used, each local result then goes to a scheduler, which queues the network work for the fetch workers. Linked worktrees of one repository share their refs, so network commands are shared too:

- `git remote get-url <remote>` and `git fetch --prune -- <remote>` run once per repository and remote, in the first checkout to arrive that uses that remote
- `git ls-remote --symref origin HEAD` runs at most once per repository, and only when the checkout that would run it has not had its default branch confirmed against the remote in the last 24 hours

The remote is the one a plain `git fetch` would contact: the upstream's remote or `branch.<name>.remote` (`.`, the repository itself, for a local upstream), otherwise the repository's only remote, otherwise `origin`. The status output names it for a branch with an upstream. For other checkouts, and when no remote has that name, one `git config --get-regexp` per repository settles it.

If that remote does not exist, there is no fetch and no second status read, and the rows become verified: there is nothing remote to compare with. Without `origin` there is no `ls-remote`, as the default branch is always `origin`'s.

Nothing is queued for a repository and remote that discovery already fetched within the last five minutes ([rationale](design-choices.md#recent-fetches-are-not-repeated)). The first checkout to arrive decides this from its record in the [discovery cache](#discovery-cache): a successful fetch of the same remote, less than five minutes old. Its siblings follow that decision, whatever their own records say. Their rows become verified without a network call or a second status read; only a checkout whose first read failed is read again.

After a fetch, every checkout runs `git status --porcelain=v2 --branch` via `Git.RefreshStatus` (identity is retained) and applies its remote's fetch error and the shared default branch. Checkouts that arrive during their remote's fetch wait in the scheduler without occupying a fetch worker; later ones reuse its result.

The Tea `Cmd` that wraps the channel is re-issued on every received message, so the UI streams one repo per turn until the channel closes.

## Action Registry

`internal/ui/manageview/registry.go` defines a list of declarative `Action` entries — each with a key, label, condition for enabling, optional confirmation gate, and a handler that returns a `tea.Cmd`. The action grid view reads this registry to render the bottom half of the Status tab. Adding a new repo action is a one-entry registry change plus the handler.

## Concurrency

- Discovery: fan-out goroutines + buffered channel.
- Fetch and pull operations sharing a resolved common Git directory are serialized by `OperationCoordinator`; local checkout operations remain independent.
- Background refresh: a 30-second `tea.Tick` posts `RefreshTickMsg`; only the main screen acts on it, and only for the selected repo.
- Background `git` calls go through `exec.CommandContext` so they respect cancellation when the app shuts down. Commands built with `git.Command` for the manage view do not.
- Background `git` calls override two repository settings that can run commands, `core.fsmonitor` and `protocol.ext.allow`. See [Repository Trust Boundary](../../SECURITY.md#repository-trust-boundary) for what this does and does not cover.
- Background `git` runs without a controlling terminal (its own session on Linux/macOS) and with `GIT_TERMINAL_PROMPT=0`, so credential and SSH passphrase prompts fail instead of drawing over the TUI; SSH agents and credential helpers still work. Interactive handoffs (`tea.ExecProcess`) keep the terminal.
- Remote work nobody explicitly asked for — discovery fetches, auto-refresh fetches, the remote default-branch query — is bounded: 30 seconds for a fetch and 15 seconds for the query. An HTTP(S) transfer is also abandoned when it stays below 1,000 bytes/s for 10 seconds. A fetch that hits either limit is reported as a remote error; a failed query keeps the known default branch. Once two calls to one host have timed out without a success in between, the scan stops contacting that host ([rationale](design-choices.md#unresponsive-hosts-are-skipped)). User-initiated fetch, pull and push are not time-limited.
- Status reads use `--no-optional-locks`, so they never take `index.lock` from a Git command the user is running elsewhere.

## Stale Lock Recovery

Inside the `git` wrapper, every command is run through `runGitOnce`. On failure, the error message is matched against a small set of well-known lock-error markers; if any match, `tryClearStaleLocks` checks each well-known `.git/*.lock` file's mtime and (when `lsof` is available) holder process, removes the lock, and retries the original command once. See `SECURITY.md` for the threat-model framing.

## Discovery Cache

Fossor has no configuration file. It stores the last complete, non-cancelled discovery snapshot of each scan in its [cache directory](../reference/cli.md#cache). Read and write failures are ignored, so the cache never prevents startup or discovery.

Each root and recursive mode has its own versioned JSON file in `scans/`, which is private and atomically replaced. Fossor processes running at the same time therefore need no lock: they never write rows of each other's scans, and if they scan the same root, one complete snapshot replaces another. A file's modification time records its last use, so loading a snapshot doesn't rewrite it.

The key is the root with symbolic links resolved. All spellings of a directory share a snapshot, and a link that is pointed elsewhere doesn't show the rows of its old target. The table still shows paths below the root as given, because that is the path you chose; cached rows are converted to that spelling when loaded, since the scan matches them by path.

The first save of a process also imports the single file of earlier versions and removes [unused snapshots](../reference/cli.md#cache). This runs in the background after the local scan, never before the first rows appear.

Cached rows are hydrated synchronously as stale and become checking as soon as their local status is read: fully actionable, and dimmed until the remote refresh lands. They are replaced progressively. A completed scan replaces the scoped snapshot, removing repositories that no longer exist. Cache contents include resolved common-Git-dir identity so linked worktrees can be grouped immediately, the time the default branch was last confirmed against the remote, and the time and remote of the last successful discovery fetch. The live scan always re-reads local state. It refreshes remote state unless `--no-fetch` is used or that fetch is less than five minutes old.

Only discovery's own successful fetches are recorded; a skipped or failed fetch leaves the record as it was. Fetches made with `f`, `F`, pull, auto-refresh or outside Fossor are not recorded, so the next launch may repeat them. Records belong to one root and recursive mode, like the rest of the snapshot.

## See Also

- [Design choices](design-choices.md) — the *why* behind each architectural pick
- [Status states reference](../reference/status-states.md) — how `Status` is computed
- [Troubleshooting](../reference/troubleshooting.md) — debug log and stale-lock recovery
