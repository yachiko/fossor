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

- **Repository discovery** scans a directory you point it at. Fossor does not follow symlinks outside the requested root.
- **Lock file removal** happens only when you press `L` in the manage view and confirm the prompt. Fossor never deletes a lock as a side effect of another command. It cannot prove that a lock is abandoned: git can hold a lock without keeping the file open, for example while a commit editor is open, so make sure no git command is running in the repo before you confirm.
- **Interactive git commands** (commit editor, rebase -i, merge conflict resolution) suspend the TUI and hand the terminal to `git`. Fossor passes through your existing environment — `$EDITOR`, `$GIT_*`, credentials helpers, etc. are honored as configured.
- **`--open-cmd` / `$FOSSOR_OPEN_CMD`** runs the configured command with the selected repository path as its only argument. Set this to something you trust.

Fossor does not perform authentication. It assumes your git credentials are configured on the machine.

## Out of Scope

- Misconfiguration of `--open-cmd` to point at something destructive.
- Bugs in your installed `git` binary or credential helpers.
- Compromise of the host machine.

## Defensive Measures

- The binary is statically built and shipped with `-s -w` stripped symbols.
- All git invocations run with `exec.CommandContext` so they respect cancellation when the TUI shuts down.
- Bulk pull/fetch parallelism is capped at 8 to avoid resource exhaustion when scanning hundreds of repos.
- Lock removal requires confirmation. The prompt shows the age of the youngest lock and whether a process has one open, or that this could not be checked (no usable `lsof`). A lock that `lsof` reports as open is never removed, and each lock is re-checked just before removal: one that was replaced or modified since the scan is kept.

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
