# Keybindings

Stability: Stable

Canonical, complete keybinding reference. The README excerpts the most common ones; this page is the authoritative source.

## Main Screen

| Key       | Action                                                         |
| --------- | -------------------------------------------------------------- |
| `Enter`   | Open the highlighted checkout in the manage view               |
| `s` / `/` | Start search (substring over name, path, branch, remote, status) |
| `t`       | Cycle status filter (`All` → `Error` → … → `Up to date`)       |
| `1`–`6`   | Sort by column (`Name`, `Branch`, `Ahead`, `Behind`, `Changes`, `Status`); press again to reverse |
| `p`       | Pull selected repo                                             |
| `P`       | Pull **all** visible (filter-aware) repos                      |
| `f`       | Fetch selected repo                                            |
| `F`       | Fetch **all** visible repos                                    |
| `d`       | Switch selected repo to its default branch                     |
| `D`       | Switch **all** visible repos to their default branches         |
| `o`       | Open in external editor (only when `--open-cmd` / `$FOSSOR_OPEN_CMD` is set) |
| `j` / `↓` | Move cursor down                                               |
| `k` / `↑` | Move cursor up                                                 |
| `Space`   | Collapse or expand the selected worktree group                  |
| `Esc`     | Exit search (when active)                                      |
| `q`       | Quit                                                           |

## Manage View — Status Tab

| Key            | Action                                              |
| -------------- | --------------------------------------------------- |
| `Up` / `Down`  | Navigate file list                                  |
| `PgUp` / `PgDn`| Scroll diff preview                                 |
| `p`            | Pull                                                |
| `R`            | Pull `--rebase`                                     |
| `u`            | Push                                                |
| `f`            | Fetch                                               |
| `d`            | Switch to default branch                            |
| `s`            | Stash                                               |
| `S`            | Stash pop                                           |
| `a`            | Stage all                                           |
| `i`            | Stage selected file                                 |
| `I`            | Unstage selected file                               |
| `c`            | Commit (inline editor; `Ctrl+S` to confirm)         |
| `C`            | Commit via `$EDITOR` (suspends TUI)                 |
| `x`            | Discard selected file's staged and unstaged changes (reset it to `HEAD`; destructive; confirms) |
| `X`            | Delete selected untracked file (destructive; confirms) |
| `U`            | `git submodule update --init`                       |
| `b`            | Rebase                                              |
| `B`            | Interactive rebase (suspends TUI)                   |
| `m`            | Merge                                               |
| `z`            | `git reset --soft HEAD~1` (undo last commit, keep staged) |
| `Z`            | `git reset --hard HEAD~1` (destructive; confirms)   |
| `L`            | Look for git lock files and remove them (destructive; confirms) |
| `k`            | Cherry-pick                                         |
| `Tab`          | Next tab                                            |
| `1`–`4`        | Jump directly to tab `Status` / `History` / `Stash` / `Branches` |
| `Esc`          | Back to main screen                                 |

## Manage View — History Tab

| Key            | Action                |
| -------------- | --------------------- |
| `Up` / `Down`  | Scroll commit log     |
| `PgUp` / `PgDn`| Page scroll           |

## Manage View — Stash Tab

| Key            | Action                              |
| -------------- | ----------------------------------- |
| `Up` / `Down`  | Navigate stash entries              |
| `PgUp` / `PgDn`| Scroll stash diff preview           |
| `p`            | Pop selected stash                  |
| `d`            | Drop selected stash (confirms)      |

## Manage View — Branches Tab

| Key            | Action                                     |
| -------------- | ------------------------------------------ |
| `Up` / `Down`  | Navigate branches                          |
| `Enter` / `s`  | Switch to branch                           |
| `n`            | Create new branch (prompts for name)       |
| `r`            | Rename branch                              |
| `d`            | Safe delete (refuses if unmerged)          |
| `D`            | Force delete (confirms)                    |

### Branch Name Input

Opened by `n` and `r`. All other keys go into the field, including `q`, `Tab` and digits.

| Key      | Action                                                                    |
| -------- | ------------------------------------------------------------------------- |
| `Enter`  | Create the branch, or rename the branch that was selected on opening      |
| `Esc`    | Cancel                                                                    |
| `Ctrl+V` | Paste from the clipboard (only the first line, as for any paste)          |

## Action Input

Opened by `m` (merge) and `k` (cherry-pick) in the Status tab. All other keys go into the field.

| Key      | Action                                                                    |
| -------- | ------------------------------------------------------------------------- |
| `Enter`  | Run the action with the text                                              |
| `Esc`    | Cancel                                                                    |
| `Ctrl+V` | Paste from the clipboard (only the first line, as for any paste)          |

## Inline Commit Editor

Pasted text keeps its line breaks.

| Key      | Action                                |
| -------- | ------------------------------------- |
| `Ctrl+S` | Confirm and commit                    |
| `Esc`    | Cancel                                |

## Global

| Key      | Action                                                          |
| -------- | --------------------------------------------------------------- |
| `Ctrl+C` | Quit immediately (cancels any in-flight discovery / bulk op)    |

## Destructive Actions

These prompt for confirmation before running:

- `Z` (Status tab) — `git reset --hard HEAD~1`
- `x` (Status tab) — reset the selected file to `HEAD`; see [Discarding a File](#discarding-a-file)
- `X` (Status tab) — delete the selected untracked file; ignored for a nested repository
- `L` (Status tab) — remove the lock files it found; see [troubleshooting](troubleshooting.md#git-reports-that-a-lock-file-exists)
- `d` (Stash tab) — drop the selected stash
- `D` (Branches tab) — force-delete the selected branch

The prompt names the affected file, stash, or branch; for several lock files it shows their number. `y` or `Y` runs the action; any other key cancels it, including `q`, `Esc`, `Tab`, and the tab numbers. `Ctrl+C` still quits. A drop prompt stays on its stash when the stash list reloads and the stash moved to another `stash@{n}`; if the stash is gone, the prompt is cancelled.

## Discarding a File

`x` discards both the staged and the unstaged changes of the selected file. Other files are not touched.

| File                                     | Result                                                             |
| ---------------------------------------- | ------------------------------------------------------------------ |
| Modified, deleted, type or mode changed  | Restored from `HEAD`                                               |
| New (staged, or added with `git add -N`) | Unstaged and deleted                                               |
| Renamed                                  | Old path restored from `HEAD`, new path unstaged and deleted       |
| Copied                                   | The copy is unstaged and deleted; the original is left as it is    |
| Conflicted                               | Refused: resolve and stage it, or abort the merge, rebase or cherry-pick |
| Untracked                                | Ignored; use `X`                                                   |
| Submodule or other nested repository     | Ignored, unless its deletion is staged, which is undone without checking it out |

In a repository without commits every staged file is new, so `x` deletes it.

## See Also

- [First run tutorial](../tutorials/first-run.md)
- [Bulk operations how-to](../how-to/bulk-operations.md)
- [Status states reference](status-states.md)
