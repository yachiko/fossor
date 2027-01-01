# Security Policy

## Supported Versions

Fossor is pre-1.0. Only the latest `0.x` release receives security fixes.

| Version | Supported |
| ------- | --------- |
| 0.1.x   | ✅        |
| < 0.1.0 | ❌        |

## Reporting a Vulnerability

Please report security vulnerabilities **privately** via GitHub Security Advisories:

1. Open the project's [Security tab](https://github.com/yachiko/fossor/security/advisories).
2. Click **Report a vulnerability**.
3. Provide a clear description, reproduction steps, and the impact you observed.

Do not open a public issue or PR for suspected vulnerabilities.

## What to Expect

- **Acknowledgement** within 5 business days.
- **Initial assessment** (severity, scope, affected versions) within 10 business days.
- **Fix or mitigation timeline** communicated once the assessment is complete.
- **Public disclosure** coordinated with the reporter; advisory and patched release published together.

## Threat Model

Fossor is a local TUI that shells out to the `git` binary on behalf of the user. The relevant threat surfaces are:

- **Repository-controlled configuration** can make `git` run commands. Fossor trusts every repository under the scan root as if you ran `git status` and `git fetch` in it yourself. See [Repository Trust Boundary](#repository-trust-boundary).
- **Repository discovery** scans a directory you point it at. Fossor does not follow symlinks outside the requested root. A recursive scan (`-r`) does not search inside the repositories it finds below that root, which limits how many nested repositories (vendored clones, test fixtures) are scanned. The root itself is exempt: if it is a repository, the directories below it are still searched.
- **Stale-lock cleanup** removes `.git/*.lock` files older than a threshold *and* not held by any live process (verified via `lsof` when available). It will not delete locks held by a running git process.
- **Interactive git commands** (commit editor, rebase -i, merge conflict resolution) suspend the TUI and hand the terminal to `git`. Fossor passes through your existing environment — `$EDITOR`, `$GIT_SSH_COMMAND`, credentials helpers, etc. are honored as configured. The exception is variables that select a repository, such as `$GIT_DIR` (see [Defensive Measures](#defensive-measures)).
- **`--open-cmd` / `$FOSSOR_OPEN_CMD`** runs the configured command with the selected repository path as its only argument. Set this to something you trust.

### Repository Trust Boundary

`git` runs commands named in a repository's own `.git/config` and hooks. `git clone` does not copy those from the remote, but an extracted archive or a copied directory brings them along. Fossor runs `git status`, `git fetch` and `git ls-remote` in every repository it finds, without a keypress.

**Do not point Fossor at a directory tree containing repositories in which you would not run `git status` yourself.** `--no-fetch` and `--no-auto-refresh` avoid the automatic remote calls, but not `git status`.

Two vectors are closed for the `git` processes Fossor runs in the background. These include scans, refreshes, and the main screen's fetch, pull and switch. The options are passed on the command line, so they override repository and user configuration, including in submodules:

- `-c core.fsmonitor=false`: a `core.fsmonitor` command is not run by `git status`. The trade-off is that repositories using Git's built-in monitor (`core.fsmonitor=true`) lose that speedup in Fossor's own calls.
- `-c protocol.ext.allow=never`: an `ext::<command>` remote is refused with an error. Git already refuses `ext` by default, but a repository's own configuration can allow it. If you use such a remote on purpose, fetch it from the manage view or outside Fossor. A `GIT_ALLOW_PROTOCOL` variable in your environment takes precedence over this option.

The following remains **unmitigated**, because disabling it would break legitimate setups. "Automatic" means it can run during a scan or auto-refresh, without a keypress:

| Configured in the repository | Automatic | After you open or act on the repository |
| ---------------------------- | --------- | --------------------------------------- |
| `filter.<driver>.clean` / `.process` | Yes: `git status`, even with `--no-fetch` | Diffs, pull, switch; `.smudge` on pull and switch |
| `core.sshCommand` (and `GIT_SSH_COMMAND` from your environment) | Yes: fetch, `ls-remote` | Fetch, pull |
| `credential.helper`, `core.askPass` | Yes: when an HTTP remote asks for credentials | Fetch, pull |
| `remote.<name>.uploadpack`, `core.gitProxy`, `core.alternateRefsCommand` | Yes: fetch; the first two also on `ls-remote` | Fetch, pull |
| Hooks in `.git/hooks`, `core.hooksPath` or `hook.<name>.command` | Yes: `reference-transaction` when a fetch updates refs, `pre-auto-gc` when it triggers maintenance | Also `post-merge`, `post-checkout`, `post-index-change` and others on pull and switch |
| `url.<base>.insteadOf` | Yes: runs nothing itself, but can redirect a remote to another host or transport | Same |
| Submodule configuration and URLs | Yes: `git status` runs a submodule's filters; fetch can contact the remotes of checked-out submodules with their own settings | Same |
| Missing objects in a partial clone | Yes: `git status` can contact the remote, even with `--no-fetch`, and run the transport commands above | Any command |
| `diff.external`, `diff.<driver>.command` / `.textconv` | No | File diff when you open a repository with changes, staged diff in the commit editor |
| `gpg.program` with `log.showSignature` | No | History tab |
| `merge.<driver>.driver` | No | Pull |
| `core.editor`, `sequence.editor` | No | Commands that need an editor, including a pull with `pull.rebase=interactive` |
| `core.pager`, `pager.<cmd>` | No | Not in background calls, whose output is not a terminal; interactive commands may use it |

The list covers the paths we know of; Git may have others.

**Manage view commands run `git` exactly as you would.** The actions that hand over the terminal, and the file diff shown on the Status tab, do not get the two options above. Opening a repository with changes is therefore enough to run its `core.fsmonitor` command.

Fossor does not perform authentication. It assumes your git credentials are configured on the machine.

## Out of Scope

- Misconfiguration of `--open-cmd` to point at something destructive.
- Bugs in your installed `git` binary or credential helpers.
- Compromise of the host machine.

## Defensive Measures

- The binary is statically built and shipped with `-s -w` stripped symbols.
- Background git invocations run with `exec.CommandContext` so they respect cancellation when the TUI shuts down. Commands built for the manage view's terminal hand-off and its file diff are not cancelled and run until they finish.
- Every `git` process runs without the inherited variables that tie Git to one repository (`GIT_DIR`, `GIT_WORK_TREE`, `GIT_INDEX_FILE` and similar), so a command can only act on the repository it was issued for. The same applies to the program started by `--open-cmd`.
- Background git invocations ignore `core.fsmonitor` and refuse `ext::` remotes, whatever the repository configures (see [Repository Trust Boundary](#repository-trust-boundary)).
- Bulk pull/fetch parallelism is capped at 8 to avoid resource exhaustion when scanning hundreds of repos.
- Stale-lock removal is gated behind both an mtime threshold and a `lsof` holder check; PRs that tighten this further are welcome.

## Verifying a Release

Every tagged release ships:

- Platform archives (`.tar.gz` / `.zip`) for linux/darwin × amd64/arm64 and windows/amd64.
- A `checksums.txt` listing the SHA-256 of every archive.
- A keyless [cosign](https://github.com/sigstore/cosign) bundle signature of `checksums.txt` (`checksums.txt.sigstore.json`, combining certificate + signature), recorded in the Rekor transparency log.
- A [SLSA v1.0](https://slsa.dev/) build provenance attestation (`*.intoto.jsonl`) covering all artifacts.

### Verify with cosign

```bash
TAG=v0.1.2   # adjust
curl -sLO https://github.com/yachiko/fossor/releases/download/${TAG}/checksums.txt
curl -sLO https://github.com/yachiko/fossor/releases/download/${TAG}/checksums.txt.sigstore.json

cosign verify-blob \
  --bundle checksums.txt.sigstore.json \
  --certificate-identity-regexp "https://github.com/yachiko/fossor/" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  checksums.txt
```

Then verify the archive you downloaded against `checksums.txt`:

```bash
sha256sum -c checksums.txt --ignore-missing
```

### Verify SLSA provenance

```bash
# Install slsa-verifier: https://github.com/slsa-framework/slsa-verifier
slsa-verifier verify-artifact \
  --provenance-path multiple.intoto.jsonl \
  --source-uri github.com/yachiko/fossor \
  --source-tag ${TAG} \
  fossor_0.1.2_linux_amd64.tar.gz
```
