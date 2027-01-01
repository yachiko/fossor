# Changelog

All notable changes to Fossor are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Fixed
- The status bar no longer shows the discovery spinner as garbage such as `?[38;2;137;179;250m⣾ ?[0m`, and the spinner now keeps animating between discovery results.
- Typing a branch name in the Branches tab (`n` / `r`) no longer triggers global shortcuts: `q` and digits are entered into the field, `Esc` cancels the input instead of leaving the manage view, and `Tab` / `Ctrl+R` no longer switch tabs or reload.
- Discarding a file's changes (`x`), deleting an untracked file (`X`), dropping a stash (`d` in the Stash tab) and force-deleting a branch (`D` in the Branches tab) now ask for confirmation, as the docs already said for some of them. The prompt names the target, and only `y` runs the action.
- Git error messages in the manage view (file list, diff, History, Stash and Branches tabs) are stripped of control characters before they reach the terminal, as the last action error already was.
- The diff panel of the Status tab now shows the content of untracked files, and of files changed before the first commit; both were always empty. A diff that fails shows its error instead of an empty panel.
- Closing the manage view or quitting now cancels file diffs that are still running instead of leaving their `git diff` processes behind.
- Diffs in the manage view are shown line by line again. The whole diff was collapsed into one line with `?` in place of every line break.
- A very large diff can no longer exhaust memory: reading stops after 20,000 lines or 2 MiB, and lines are cut at 4 KiB. A truncated diff ends with a notice.
- Opening a large diff no longer freezes the manage view: diffs are coloured in the background.
- Moving to another file or stash stops the `git` process that was still producing the previous diff.
- Dropping or popping a stash in the Stash tab always acts on the selected stash. Fossor addressed it by its position, `stash@{n}`, so a stash pushed, popped or dropped elsewhere in the meantime could make it drop or apply a different stash than the one named in the prompt. If the stash is gone, nothing is changed and the list reloads. The reason a pop or drop failed is now shown in the Stash tab.
- A failed action in the manage view shows git's message, up to 4 lines, instead of `exit status 1`: for all local actions and for merge, rebase and cherry-pick. Failures in the Branches tab, which were visible only in the Status tab, are now shown there too. Line breaks in the message are no longer replaced with `?`.
- The hint that `L` checks lock files now appears when an action fails because of a lock file.
- Discarding a rename is one action that stops at the first step that fails. Discarding a staged rename, which git refuses, used to be reported as done.
- Loading a diff no longer updates the index, whose lock could make an action running at the same time fail.
- The Merged column of the Branches tab is now right for a branch that is checked out in another worktree. Such a branch was always shown as not merged.
- The Branches tab shows and acts on a branch by its own name when a tag has the same name. It was listed as `heads/<name>`, which git does not accept for switching or deleting, and a tag named like the default branch was used for the comparison instead of the branch.
- The Branches tab reloads when the repository's default branch changes while the manage view is open. It kept comparing with the previous one.
- `x` in the manage view can discard a staged rename, a staged deletion and a staged new file. Git refused the first two, and the third was reported as done although nothing had changed.
- Discarding a deleted or renamed file no longer overwrites an untracked or ignored file or directory that is in its place. Nothing is changed then, and the message names what is in the way.
- Renaming a branch (`r` in the Branches tab) always renames the branch the input was opened for. If the list reloaded in a different order while the name was being typed, another branch was renamed. The selection now also stays on its branch when the list reloads. If the branch to rename or force-delete is gone by the time of the answer, nothing runs and a message says so.
- The cursor of the branch-name input blinks, `Ctrl+V` pastes into it, and pasting several lines enters only the first instead of joining them.
- While a branch name is being typed, the help line shows the keys of the input (`enter`, `esc`) instead of those of the Branches tab, which do not work then.
- `Enter` on an empty branch name, or on an unchanged one when renaming, says why nothing happens and keeps the input open. An unchanged name was passed to git, which reported success.
- The manage view no longer crashes when the terminal is narrower than 4 columns, which some report for a moment while starting or being resized. From 80×24 up it is never taller than the terminal; wide characters, the selected branch and a help line that needs two rows used to push its top off the screen.
- Messages that the manage view shows about itself, such as `commit: empty message` or a failed refresh, disappear after 3 seconds like all others. They stayed until something replaced them. The timer of an older message no longer removes one of the manage view before its time, and the notice that lock files were found stays until they are reviewed or an action ends.
- Errors of several lines in the manage view no longer show `?` in place of line breaks. The file, stash, commit and branch lists and the diffs show up to 4 lines; the status line shows the one that explains the error best, cut to the width of the terminal, and the rest appears where the result of an action does.
- Lists that were still loading when the manage view closed no longer count as failed, as was already the case for diffs.
- While a branch to merge or a commit to cherry-pick is being typed, the help line shows the keys of the input (`enter`, `esc`), and pasting several lines enters only the first instead of joining them. Pasting text with Windows line breaks into the inline commit editor no longer doubles them.
- Switching to, renaming and deleting a branch works when its name contains a C1 control character or malformed UTF-8. Such a character is displayed as `?` or `�`, and that was also the name passed to git, which does not exist.
- A nested repository without an entry in `.gitmodules` is treated like a submodule in the file list: it is labelled `[sub]`, has a submodule diff, and `x` and `X` ignore it. It was offered like a file. Discarding it failed with a misleading message, and deleting an untracked one was reported as done although git had skipped it. The same applied to submodules with a space in their name.

### Added
- `CONTRIBUTING.md`, `SECURITY.md`, `CHANGELOG.md`.
- Diátaxis-structured documentation under `docs/` (tutorials, how-to, reference, explanation, plus `index.md` and `style.md`).
- Keyless cosign signing of `checksums.txt` on every release (Rekor-backed; verify via `cosign verify-blob`).
- SLSA v1.0 build provenance attestation for every release artifact (`multiple.intoto.jsonl`; verify via `slsa-verifier`).
- `SECURITY.md` now documents the cosign + SLSA verification flow with copy-pasteable commands.

### Security
- Strip C0/C1 control characters from repo-supplied strings (commit subjects, author names, branch refs, file paths, branch listings) before they reach the terminal. Prevents ANSI/escape-sequence injection that could spoof TUI elements or hijack the cursor. Exported `git.Sanitize` so the `manageview` branch parser can use the same helper.
- **Fix RCE in rebase action via poisoned `DefaultBranch` (F1/F2).** Every git command that passes a repo- or user-controlled refspec now inserts a `--` separator before the value. Previously, a poisoned `.git/refs/remotes/origin/HEAD` containing `ref: refs/remotes/origin/--exec=<cmd>` allowed silent command execution when the user pressed `b` (rebase) or `B` (rebase -i) on a tracking branch with commits ahead — `git rebase --exec=<cmd>` runs `<cmd>` after every replayed commit. Same defense applied to: `git switch`, `git rev-list`, `git merge`, `git cherry-pick`, `git branch --merged`, `git branch -m / -d / -D`, and the `git branch <name>` branch-create path. Added a regression test exercising every affected action.

### Changed
- **Lock files are no longer removed automatically.** Fossor used to delete `.git/*.lock` files older than 5 seconds whenever a git command reported a lock error, then retry it, which could delete a lock that a running git process still relied on. A lock error is now reported as is. To remove a leftover lock, press `L` in the Status tab of the manage view: it looks for lock files, shows their age and whether a process has them open, and removes them only after confirmation.
- Discovery parallelism is no longer a flat 50. It now scales with the machine (`4×NumCPU`, floored at 8, capped at 16). On directories with hundreds of repos this reduces peak file-descriptor pressure on macOS (default `ulimit -n` of 256) without measurably hurting throughput.
- CodeQL workflow (`security-and-quality` query pack) running on push, PR, and a weekly schedule.
- Local actions in the manage view (stage, unstage, discard, delete, stash, reset, switch, and the Branches tab operations) run without leaving the TUI, so the screen no longer flashes. While one runs, the status bar says so and other actions are ignored. Closing the view does not stop it; quitting does.
- The Branches tab opens and reloads faster, above all with many branches: it starts one `git` process instead of two plus one per branch. Git older than 2.41 needs three, or four the first time.
- When the default branch exists only on `origin`, the Branches tab compares with `origin`'s copy instead of showing `?`.
- **Discarding a file (`x`) now includes its staged changes**: the file is reset to `HEAD` in the index and in the working tree. A file that is new since `HEAD` is deleted, and a rename is undone. The prompt says which of these will happen. Before, only unstaged edits were discarded. Conflicted files are refused, because resetting one would pick a side of the conflict.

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
