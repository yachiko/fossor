# Changelog

All notable changes to Fossor are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Fixed
- The status bar no longer shows the discovery spinner as garbage such as `?[38;2;137;179;250m⣾ ?[0m`, and the spinner now keeps animating between discovery results.
- Typing a branch name in the Branches tab (`n` / `r`) no longer triggers global shortcuts: `q` and digits are entered into the field, `Esc` cancels the input instead of leaving the manage view, and `Tab` / `Ctrl+R` no longer switch tabs or reload.
- The status bar always stays two lines tall: it shows only the first line of a multi-line git error and cuts messages and key help that are too long for the terminal with `…`, so long errors no longer push the top of the screen out of view.
- Status messages keep their full display time: an older message's timer no longer clears a newer one, and scan progress no longer overwrites operation results and errors. Progress reappears once the message expires.
- Bulk pull, fetch and switch no longer read the repo list from a background goroutine while it is being updated and re-sorted.
- Bulk pull, fetch and switch report their outcome once, after the last repo has finished, with counts and the names of failed repos, e.g. `Bulk pull complete: 12 ok, 2 failed (api, web)`. Previously the message said only `Bulk pull complete`, even if every repo failed, and a late `pull x done` could replace it.
- Bulk pull and fetch now update each row's remote state like `p` and `f` do: a failure marks the row as a remote error, and a success marks it as verified.
- Bulk pull and fetch include rows marked as a remote error, so pressing `P` or `F` again retries them, and show a message when no visible repo is eligible instead of doing nothing.
- A default branch confirmed against the remote is no longer replaced by local detection when a repo is refreshed. Previously, in repos whose local `origin/HEAD` is missing or outdated, auto-refresh, pull, fetch, switch or a visit to the manage view brought back the wrong default branch and status, and switch-to-default and rebase then targeted that branch.
- Rows no longer stay dimmed after the scan when you act on a repository while its discovery fetch is pending. A fetch that the action displaced, including those of sibling worktrees, now runs afterwards, and a fetch result that arrives after the action still updates the default branch, `Ahead` / `Behind` and the remote state without undoing what the action changed. `Scan complete` appears once these rows are done.
- The periodic auto-refresh now updates the `remote error` state of the selected repo: a success clears it and a failure sets it with its reason, without a status message. Previously the outcome was ignored, so a row could stay marked for the rest of the session although its remote was reachable again. With `--no-fetch`, auto-refresh still leaves the state alone.
- The main screen uses the full height of the terminal: the key help sits on the last line and the table shows one more row. Resizing keeps the selected row in view.
- Lines of the main screen no longer wrap and push the table out of place in terminals narrower than about 76 columns, or with long worktree group names at any width. As the terminal narrows, `Branch` shrinks first, then `Changes`, `Ahead`, `Behind` and `Branch` disappear; the name and the status stay. Names with wide or combining characters no longer shift the columns after them.
- `Scan complete` and other informational messages no longer replace an error that is still being displayed; the latest one appears once the error clears or you press a key. A newer error is shown at once.
- The status bar shows that a scan is running from the first frame on, instead of staying empty until the first repo is found.
- Bulk pull, fetch and switch say why there is nothing to do. `D` no longer claims that all visible repos are on their default branch when the scan has not read them yet, and all three distinguish that case from an empty list.

### Added
- `CONTRIBUTING.md`, `SECURITY.md`, `CHANGELOG.md`.
- Diátaxis-structured documentation under `docs/` (tutorials, how-to, reference, explanation, plus `index.md` and `style.md`).
- Keyless cosign signing of `checksums.txt` on every release (Rekor-backed; verify via `cosign verify-blob`).
- SLSA v1.0 build provenance attestation for every release artifact (`multiple.intoto.jsonl`; verify via `slsa-verifier`).
- `SECURITY.md` now documents the cosign + SLSA verification flow with copy-pasteable commands.
- The main screen shows why a repo is marked `remote error`: select the row, and the status bar names the reason, e.g. `api: Could not resolve host: example.org`. It stays available until a pull or fetch succeeds.

### Security
- Strip C0/C1 control characters from repo-supplied strings (commit subjects, author names, branch refs, file paths, branch listings) before they reach the terminal. Prevents ANSI/escape-sequence injection that could spoof TUI elements or hijack the cursor. Exported `git.Sanitize` so the `manageview` branch parser can use the same helper.
- **Fix RCE in rebase action via poisoned `DefaultBranch` (F1/F2).** Every git command that passes a repo- or user-controlled refspec now inserts a `--` separator before the value. Previously, a poisoned `.git/refs/remotes/origin/HEAD` containing `ref: refs/remotes/origin/--exec=<cmd>` allowed silent command execution when the user pressed `b` (rebase) or `B` (rebase -i) on a tracking branch with commits ahead — `git rebase --exec=<cmd>` runs `<cmd>` after every replayed commit. Same defense applied to: `git switch`, `git rev-list`, `git merge`, `git cherry-pick`, `git branch --merged`, `git branch -m / -d / -D`, and the `git branch <name>` branch-create path. Added a regression test exercising every affected action.
- **Redact credentials in Git error text.** A remote URL such as `https://user:EXAMPLE-TOKEN@host/org/repo.git` can carry a password or token, and Git and servers repeat such URLs in errors. Fossor showed that text for several seconds after a failed pull or fetch, where a shared screen, a recording or a screenshot exposed it. Every error from a Git process now has user info in URLs, `user:secret@host`, token parameters such as `?private_token=` and `Authorization` headers replaced with `***` as soon as it is created. The same filter, exported as `git.RedactCredentials`, covers the remote error reason, failed open commands, the debug log and the discovery cache. Errors of actions in the manage view that hand the terminal to Git are printed by Git itself and are not filtered.

### Changed
- Discovery parallelism is no longer a flat 50. It now scales with the machine (`4×NumCPU`, floored at 8, capped at 16). On directories with hundreds of repos this reduces peak file-descriptor pressure on macOS (default `ulimit -n` of 256) without measurably hurting throughput.
- CodeQL workflow (`security-and-quality` query pack) running on push, PR, and a weekly schedule.
- Discovery fetches once per repository and remote instead of once per checkout. Linked worktrees whose branches track the same remote share a single `git fetch`, and all worktrees of a repository share one default-branch query, so a repository with many worktrees no longer delays the scan.
- The repo list stays responsive while large directories are scanned: results that arrive together are applied and drawn once instead of one by one, and cached rows appear faster at startup. Rows with equal values no longer swap places on every update when the list is sorted in descending order.
- A repo marked `remote error` stays usable for local work: `d` and `D` switch it to its default branch, and its manage view accepts every key instead of only pull and fetch. Being offline or off VPN, or a single failed auto-refresh, no longer locks a repo. The mark and its reason stay until a pull or fetch succeeds. Only `stale` rows, which the scan has not read yet, are still locked.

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
