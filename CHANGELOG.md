# Changelog

All notable changes to Fossor are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added
- `CONTRIBUTING.md`, `SECURITY.md`, `CHANGELOG.md`.
- Diátaxis-structured documentation under `docs/` (tutorials, how-to, reference, explanation, plus `index.md` and `style.md`).
- Keyless cosign signing of `checksums.txt` on every release (Rekor-backed; verify via `cosign verify-blob`).
- SLSA v1.0 build provenance attestation for every release artifact (`multiple.intoto.jsonl`; verify via `slsa-verifier`).
- `SECURITY.md` now documents the cosign + SLSA verification flow with copy-pasteable commands.
- `FOSSOR_DEBUG=1` records where each scan spends its time in `~/.cache/fossor/debug.log`: the directory walk, each repository's status read, each fetch with its host and time in the queue, and a summary per phase. No remote URLs or credentials are logged. `docs/how-to/find-slow-scans.md` explains how to read it. The log is now readable only by its owner and is rotated at start-up once it exceeds 5 MiB.

### Security
- Strip C0/C1 control characters from repo-supplied strings (commit subjects, author names, branch refs, file paths, branch listings) before they reach the terminal. Prevents ANSI/escape-sequence injection that could spoof TUI elements or hijack the cursor. Exported `git.Sanitize` so the `manageview` branch parser can use the same helper.
- **Fix RCE in rebase action via poisoned `DefaultBranch` (F1/F2).** Every git command that passes a repo- or user-controlled refspec now inserts a `--` separator before the value. Previously, a poisoned `.git/refs/remotes/origin/HEAD` containing `ref: refs/remotes/origin/--exec=<cmd>` allowed silent command execution when the user pressed `b` (rebase) or `B` (rebase -i) on a tracking branch with commits ahead — `git rebase --exec=<cmd>` runs `<cmd>` after every replayed commit. Same defense applied to: `git switch`, `git rev-list`, `git merge`, `git cherry-pick`, `git branch --merged`, `git branch -m / -d / -D`, and the `git branch <name>` branch-create path. Added a regression test exercising every affected action.
- Background git calls no longer run commands from a repository's `core.fsmonitor` setting or `ext::` remote URL. Previously, scanning a directory was enough to run a command named in the `.git/config` of any repository in it: `git status` runs a `core.fsmonitor` hook, and `git fetch` / `git ls-remote` run an `ext::` remote's command when the same config allows that transport. Every background call now passes `-c core.fsmonitor=false` and `-c protocol.ext.allow=never`. Repositories using Git's built-in fsmonitor lose its speedup in these calls, and `ext::` remotes must be fetched from the manage view or outside Fossor. Other repository-controlled settings, such as filters, hooks and `core.sshCommand`, can still run commands; `SECURITY.md` now describes this trust boundary.

### Changed
- Discovery parallelism is no longer a flat 50. It now scales with the machine (`4×NumCPU`, floored at 8, capped at 16). On directories with hundreds of repos this reduces peak file-descriptor pressure on macOS (default `ulimit -n` of 256) without measurably hurting throughput.
- CodeQL workflow (`security-and-quality` query pack) running on push, PR, and a weekly schedule.
- Discovery fetches once per repository and remote instead of once per checkout. Linked worktrees whose branches track the same remote share a single `git fetch`, and all worktrees of a repository share one default-branch query, so a repository with many worktrees no longer delays the scan.
- `-r` / `--recursive` stops at each repository it finds instead of walking its working tree, which makes recursive scans faster. Clones and linked worktrees located inside another repository are no longer listed; worktrees located next to their repository still are. The scanned directory itself is exempt: if it is a repository, it is listed and the directories below it are still scanned.
- Discovery no longer repeats a fetch it made less than five minutes ago, so reopening Fossor shows verified rows without waiting for the network. `Ahead` / `Behind` can therefore be up to five minutes behind the remote right after launch; `f` / `F` always fetch.
- Background refreshes run no `git fetch` and no `git ls-remote` where a plain `git fetch` would find no remote to contact: a repository without remotes, or a checkout without an upstream among several remotes of which none is called `origin`. Its row is verified without network access, because there is nothing remote to compare with.
- Background remote calls give up on an unresponsive remote sooner: a fetch after 30 seconds and the default-branch query after 15 seconds (both were two minutes), and an HTTP(S) transfer as soon as it stays below 1,000 bytes/s for 10 seconds. `f`, `F`, `p` and `P` still have no time limit.
- Once background calls to a host have timed out twice without a success in between, the scan skips the fetches still queued for that host and marks their rows `remote error`. Previously 40 repositories on an unreachable host kept a scan running for six minutes.
- Discovery queues up to 256 results for the UI instead of 32, so status reads no longer pause while the screen takes long to draw.
- The cache and the debug log are now in the platform's cache directory: `$XDG_CACHE_HOME/fossor` on Linux, if that variable is set, `~/Library/Caches/fossor` on macOS and `%LocalAppData%\fossor` on Windows. Files in `~/.cache/fossor`, the previous location on every platform, are moved there.
- The cache forgets directories that were not scanned for 180 days, those that no longer exist and were not scanned for 30 days, and the least recently scanned ones beyond 50. Previously it kept the repository paths of every directory ever scanned.

### Fixed
- Background fetches name their remote, so the one Fossor groups checkouts by, contacts and records is always the same. It is the remote a plain `git fetch` would pick, including a repository's only remote when that is not called `origin`. `fetch.all` no longer affects background fetches; `f` / `F` still run a plain `git fetch --prune`.
- Timeout errors name the operation that timed out, such as `fetch from origin timed out after 30s`, instead of a Git option.
- Git commands always act on the repository shown in the UI. Previously, when Fossor inherited `GIT_DIR`, `GIT_WORK_TREE`, `GIT_INDEX_FILE` or a similar variable, for example from a Git hook, `git rebase --exec` or a shell that exports them for a bare dotfiles repository, every row was read from that one repository, and stage, commit, reset, stash and branch actions changed it. Fossor now removes these variables from every `git` process and from the program started by `--open-cmd`, and names the ones it ignores on stderr at start-up. Inherited `-c` options (`GIT_CONFIG_COUNT`, `GIT_CONFIG_PARAMETERS`) and all other variables still reach Git.
- Fossor processes running at the same time no longer discard each other's cached rows. Each scanned directory now has its own cache file; an existing `repositories.json` is imported and removed.
- Starting Fossor with another spelling of a scanned directory, such as a symbolic link to it, shows its cached rows at once instead of an empty table.
- A cache written by a newer version of Fossor is no longer overwritten.
- `fossor -r <path>` finds repositories when `<path>` is a symbolic link to a directory. Previously it listed nothing.
- An empty or dangling `.git` in a plain directory no longer makes `-r` skip the repositories below it. If the directory is located inside a repository, it is also no longer listed with that repository's status. A `.git` file with unusable content no longer produces an error row.

### Security
- Pinned every third-party GitHub Action to a full commit SHA (with the major version in a trailing comment) so a compromise of `actions/checkout`, `actions/setup-go`, `goreleaser/goreleaser-action`, or `golangci/golangci-lint-action` can't silently land in CI via a moved tag. Dependabot will keep the SHAs current.
- Added explicit `permissions: contents: read` to the CI workflow (the Lint workflow already had this; the Release workflow keeps its `contents: write`).

## [0.1.2] - 2026-05-26

Hardening pass: CI now exercises the race detector and runs `golangci-lint`; the codebase was scrubbed clean against the latter. README gains a project logo.

### Added
- Race detector enabled in CI (`go test -race ./...`).
- `golangci-lint` workflow with `.golangci.yml` (standard linter set + misspell + gofmt).
- Dependabot config covering Go modules and GitHub Actions, with grouped charmbracelet/* and golang.org/x/* updates.
- Project logo (`logo.png`) shown in README header.

### Changed
- `golangci-lint-action` bumped from v6 → v7 to match the v2 linter pin.

### Fixed
- All errcheck findings (`Close`/`Fprintf`/`Sscanf`/`Mkdir` return values are now explicitly handled or discarded).
- All staticcheck QF1012 findings (`b.WriteString(fmt.Sprintf(...))` → `fmt.Fprintf(&b, ...)`).

## [0.1.1] - 2026-05-25

Patch release fixing the `--version` display for users installing via `go install`.

### Fixed
- `--version` now reports the module version when installed via `go install <module>@<version>` (falls back to `debug.ReadBuildInfo()` when `-ldflags` did not inject a value). Plain `go build` from a working tree still reports `dev`.

## [0.1.0] - 2026-05-25

Initial public release.

### Added
- Terminal UI for managing multiple Git repositories from a single screen, built on Bubble Tea.
- Repository discovery with parallel fetching and live streaming results to the UI.
- Main screen: sortable, filterable table of all repos with status counts header.
- Manage view: four-tab workspace (Status / History / Stash / Branches) per repo.
- Status tab with file list, pretty diffs, staged/unstaged indicators, submodule detection, and a full action grid (pull, push, fetch, rebase, stash, commit, restore, delete, submodule update, …).
- Inline commit editor (write commit message in-app with staged diff visible, or hand off to `$EDITOR`).
- Interactive git commands (commit editor, `rebase -i`, merge conflicts) suspend the TUI and hand the terminal to `git`.
- Branches tab: switch / create / rename / delete (safe + force) with ahead-behind indicators relative to the default branch.
- Stash tab: list, diff preview, pop, drop.
- History tab: scrollable commit log.
- Periodic background refresh of the selected repo every 30s; `--no-auto-refresh` to disable.
- Bulk operations from the main screen: pull all, fetch all, switch all to default branch (parallelism capped at 8).
- Optional `--open-cmd` (or `$FOSSOR_OPEN_CMD`) to open the selected repo in an external editor with `o`.
- Stale `.git/*.lock` recovery: locks older than 5s and not held by any process per `lsof` are removed automatically; `FOSSOR_DEBUG=1` logs the recoveries to `~/.cache/fossor/debug.log`.
- `--version` flag (Cobra-wired), `--recursive` (-r), `--no-fetch`, `--no-auto-refresh`, `--open-cmd`.
- CI workflow (`go vet`, `go test`, `go build` on `ubuntu-latest`).
- GoReleaser release workflow producing archives for linux/darwin (amd64 + arm64) and windows/amd64 plus a `checksums.txt` per tag.
- MIT License.
- README with screenshot, install instructions, keyboard cheatsheet, and a development section.

[Unreleased]: https://github.com/yachiko/fossor/compare/v0.1.2...HEAD
[0.1.2]: https://github.com/yachiko/fossor/compare/v0.1.1...v0.1.2
[0.1.1]: https://github.com/yachiko/fossor/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/yachiko/fossor/releases/tag/v0.1.0
