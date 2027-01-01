package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yachiko/fossor/internal/gitexec"
)

// Git defines the interface for git operations.
type Git interface {
	GetRepoInfo(ctx context.Context, path string) (RepoInfo, error)
	RefreshStatus(ctx context.Context, repo RepoInfo) (RepoInfo, error)
	DetectDefaultBranch(ctx context.Context, path string) string
	GetRemoteDefaultBranch(ctx context.Context, path string) (string, error)
	GetBranch(ctx context.Context, path string) (string, error)
	GetRemote(ctx context.Context, path string) (string, error)
	GetAheadBehind(ctx context.Context, path, branch string) (int, int, error)
	GetChanges(ctx context.Context, path string) ([]ChangeInfo, error)
	GetFileDiff(ctx context.Context, path, filePath string, isSubmodule bool) (string, error)
	GetStagedDiff(ctx context.Context, path string) (string, error)
	GetStashes(ctx context.Context, path string) ([]StashInfo, error)
	GetStashDiff(ctx context.Context, path, ref string) (string, error)
	GetBranches(ctx context.Context, path, defaultBranch string) ([]BranchInfo, error)
	GetLog(ctx context.Context, path string, n int) ([]CommitInfo, error)
	// Fetch is the user's fetch: a bare `git fetch`, so Git picks the remote.
	Fetch(ctx context.Context, path string) error
	// FetchRemote fetches one configured remote in the background.
	FetchRemote(ctx context.Context, path, remote string) error
	// RemoteURL returns the URL Git contacts for remote, or ErrNoSuchRemote.
	RemoteURL(ctx context.Context, path, remote string) (string, error)
	// RemoteConfig reads what decides which remote a bare `git fetch` contacts.
	RemoteConfig(ctx context.Context, path string) (RemoteConfig, error)
	Pull(ctx context.Context, path string) (string, error)
	Push(ctx context.Context, path string) (string, error)
	RunCommand(ctx context.Context, path string, args ...string) (string, error)
	SwitchBranch(ctx context.Context, path, branch string) (string, error)
	RunShellCommand(ctx context.Context, dir string, name string, args ...string) (string, error)
}

// ExecGit implements Git using os/exec.
type ExecGit struct{}

func NewExecGit() *ExecGit {
	return &ExecGit{}
}

// Command constructs a Git process for interactive terminal handoff. Callers
// use it with tea.ExecProcess when Git must own the terminal (for example an
// editor or interactive rebase); background work should use the Git interface.
// It runs Git as the user would, without hardeningOptions.
func Command(path string, args ...string) *exec.Cmd {
	return gitexec.Command(context.Background(), append([]string{"-C", path}, args...)...)
}

// ReportIgnoredEnv writes one line to w, and to the debug log, if the
// environment names a repository that Fossor's Git commands ignore. Values are
// left out; they are paths the user may not want on screen.
func ReportIgnoredEnv(w io.Writer) {
	names := gitexec.IgnoredVars()
	if len(names) == 0 {
		return
	}
	notice := fmt.Sprintf("ignoring %s from the environment", strings.Join(names, ", "))
	_, _ = fmt.Fprintln(w, "fossor: "+notice)
	debugLog("%s", notice)
}

func (g *ExecGit) run(ctx context.Context, path string, args ...string) (string, error) {
	out, err := g.runRaw(ctx, path, args...)
	if err == nil {
		return strings.TrimSpace(out), nil
	}
	return "", err
}

// runRaw is run's counterpart for Git output whose whitespace is significant.
func (g *ExecGit) runRaw(ctx context.Context, path string, args ...string) (string, error) {
	out, err := runGitRawOnce(ctx, path, args...)
	if err == nil || !looksLikeLockError(err.Error()) {
		return out, err
	}
	cleared, _ := tryClearStaleLocks(ctx, path)
	if len(cleared) == 0 || ctx.Err() != nil {
		return out, err
	}
	return runGitRawOnce(ctx, path, args...)
}

func runGitOnce(ctx context.Context, path string, args ...string) (string, error) {
	out, err := runGitRawOnce(ctx, path, args...)
	return strings.TrimSpace(out), err
}

// hardeningOptions close two ways for a repository's own config to run a
// command during a scan: a core.fsmonitor hook runs on every status, and an
// ext:: remote URL runs its command on every fetch once the same config allows
// that transport. Options given with -c override all config files and reach
// submodules too. They do not make an untrusted repository safe; SECURITY.md
// lists what remains.
var hardeningOptions = []string{
	"-c", "core.fsmonitor=false",
	"-c", "protocol.ext.allow=never",
}

func runGitRawOnce(ctx context.Context, path string, args ...string) (string, error) {
	allArgs := slices.Concat(hardeningOptions, []string{"-C", path}, args)
	cmd := gitexec.Command(ctx, allArgs...)
	// Fail rather than prompt for credentials underneath the TUI.
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0")
	detach(cmd)
	// Do not wait indefinitely for descendants that inherited the output pipes.
	cmd.WaitDelay = time.Second

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState.Success() {
		err = nil
	}
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return stdout.String(), fmt.Errorf("git %s timed out: %w", subcommand(args), ctx.Err())
		}
		return stdout.String(), fmt.Errorf("%s: %w", strings.TrimSpace(stderr.String()), err)
	}
	return stdout.String(), nil
}

// subcommand returns the Git command in args, skipping global options.
func subcommand(args []string) string {
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "-c" || args[i] == "-C":
			i++ // its value
		case !strings.HasPrefix(args[i], "-"):
			return args[i]
		}
	}
	return "command"
}

// Sanitize makes untrusted text safe for terminal display. It preserves valid
// UTF-8, replaces malformed byte sequences with U+FFFD, and neutralizes C0,
// C1, and DEL controls (tabs remain allowed for existing layout behavior).
// It is deliberately a rendering-boundary function: Git acquisition retains
// raw values for subsequent Git commands.
func Sanitize(s string) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	var b strings.Builder
	b.Grow(len(s))
	for _, c := range s {
		switch {
		case c == '\t':
			b.WriteRune(c)
		case c < 0x20, c == 0x7f, c >= 0x80 && c < 0xa0:
			b.WriteByte('?')
		default:
			b.WriteRune(c)
		}
	}
	return b.String()
}

// staleLockThreshold is how long a *.lock file must be untouched before we
// consider it abandoned. Package-level so tests can override it.
var staleLockThreshold = 5 * time.Second

// lockErrorMarkers are substrings git uses when refusing to run because of an
// existing lock file. Matching any of them in stderr triggers the stale-lock
// recovery path.
var lockErrorMarkers = []string{
	"Another git process seems to be running",
	"Unable to create '",
	"could not lock",
	"cannot lock ref",
}

func looksLikeLockError(s string) bool {
	for _, m := range lockErrorMarkers {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}

// tryClearStaleLocks scans the well-known lock files under the resolved git dir and
// removes any that look genuinely abandoned (mtime older than
// staleLockThreshold and not held by any process per lsof, if available). It
// returns the list of removed paths. Never removes a lock that could still be
// held by a live process.
func tryClearStaleLocks(ctx context.Context, repoPath string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	gitDir, err := runGitOnce(ctx, repoPath, "rev-parse", "--path-format=absolute", "--git-dir")
	if err != nil {
		return nil, err
	}
	gitDirs := []string{gitDir}
	if commonDir, err := runGitOnce(ctx, repoPath, "rev-parse", "--path-format=absolute", "--git-common-dir"); err == nil && filepath.Clean(commonDir) != filepath.Clean(gitDir) {
		gitDirs = append(gitDirs, commonDir)
	}
	var candidates []string
	for _, dir := range gitDirs {
		candidates = append(candidates,
			filepath.Join(dir, "index.lock"),
			filepath.Join(dir, "HEAD.lock"),
			filepath.Join(dir, "packed-refs.lock"),
		)
		if matches, err := filepath.Glob(filepath.Join(dir, "refs", "remotes", "origin", "*.lock")); err == nil {
			candidates = append(candidates, matches...)
		}
		if matches, err := filepath.Glob(filepath.Join(dir, "refs", "heads", "*.lock")); err == nil {
			candidates = append(candidates, matches...)
		}
	}

	var cleared []string
	for _, lock := range candidates {
		if err := ctx.Err(); err != nil {
			return cleared, err
		}
		info, err := os.Stat(lock)
		if err != nil {
			continue
		}
		if time.Since(info.ModTime()) < staleLockThreshold {
			continue
		}
		if lockHasHolder(ctx, lock) {
			continue
		}
		age := time.Since(info.ModTime())
		if err := os.Remove(lock); err == nil {
			cleared = append(cleared, lock)
			debugLog("stale-lock cleared repo=%s lock=%s age=%s", repoPath, lock, age.Truncate(time.Millisecond))
		}
	}
	return cleared, nil
}

// debugLog appends a line to ~/.cache/fossor/debug.log when FOSSOR_DEBUG=1.
// Stays silent (and never errors out the caller) when the env var is unset or
// the cache dir is unwritable — diagnostics are best-effort.
func debugLog(format string, args ...any) {
	if os.Getenv("FOSSOR_DEBUG") != "1" {
		return
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	dir := filepath.Join(home, ".cache", "fossor")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(dir, "debug.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	_, _ = fmt.Fprintf(f, "%s "+format+"\n", append([]any{time.Now().Format(time.RFC3339)}, args...)...)
}

// lockHasHolder uses lsof (if available) to check whether any process holds
// the lock file open. Returns true on positive identification of a holder,
// false otherwise (including when lsof is missing or errors out — we only want
// to *block* removal on confirmed live holders, not on tool absence).
func lockHasHolder(ctx context.Context, lock string) bool {
	if _, err := exec.LookPath("lsof"); err != nil {
		return false
	}
	out, err := exec.CommandContext(ctx, "lsof", "-t", lock).Output()
	if err != nil {
		return false
	}
	return len(strings.TrimSpace(string(out))) > 0
}

func (g *ExecGit) DetectDefaultBranch(ctx context.Context, path string) string {
	commonDir, _ := g.commonGitDir(ctx, path)
	return g.detectDefaultBranch(ctx, path, commonDir)
}

// detectDefaultBranch resolves the default branch from an already known common
// git dir, spawning at most one Git process when the loose symref is absent.
func (g *ExecGit) detectDefaultBranch(ctx context.Context, path, commonDir string) string {
	const remotePrefix = "refs/remotes/origin/"
	// Fast path: read symref file directly from Git's resolved common dir.
	if commonDir != "" {
		if data, err := os.ReadFile(filepath.Join(commonDir, "refs", "remotes", "origin", "HEAD")); err == nil {
			ref := strings.TrimSpace(string(data))
			if strings.HasPrefix(ref, "ref: "+remotePrefix) {
				return ref[len("ref: "+remotePrefix):]
			}
		}
	}

	// Fallback: one ref query covers other ref backends and the common local
	// branch names, including packed refs and linked worktrees.
	out, err := g.run(ctx, path, "for-each-ref", "--format=%(refname)%00%(symref)",
		"refs/remotes/origin/HEAD", "refs/heads/main", "refs/heads/master")
	if err == nil {
		refs := make(map[string]string)
		for _, line := range strings.Split(out, "\n") {
			if name, target, ok := strings.Cut(line, "\x00"); ok {
				refs[name] = target
			}
		}
		if target := refs["refs/remotes/origin/HEAD"]; strings.HasPrefix(target, remotePrefix) {
			return target[len(remotePrefix):]
		}
		for _, name := range []string{"main", "master"} {
			if _, ok := refs["refs/heads/"+name]; ok {
				return name
			}
		}
	}

	return "main"
}

// ErrNoRemoteHEAD reports a remote that answered but advertises no HEAD symref.
var ErrNoRemoteHEAD = errors.New("remote HEAD symref not found")

// GetRemoteDefaultBranch returns origin's advertised HEAD branch without
// changing any local refs.
func (g *ExecGit) GetRemoteDefaultBranch(ctx context.Context, path string) (string, error) {
	// Only discovery queries this, so it is always background work.
	out, err := g.run(ctx, path, slices.Concat(stallOptions, []string{"ls-remote", "--symref", "origin", "HEAD"})...)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 3 && fields[0] == "ref:" && fields[2] == "HEAD" {
			const prefix = "refs/heads/"
			if strings.HasPrefix(fields[1], prefix) {
				return fields[1][len(prefix):], nil
			}
		}
	}
	return "", ErrNoRemoteHEAD
}

func (g *ExecGit) GetBranch(ctx context.Context, path string) (string, error) {
	out, err := g.run(ctx, path, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return "", err
	}
	return out, nil
}

func (g *ExecGit) GetRemote(ctx context.Context, path string) (string, error) {
	out, err := g.run(ctx, path, "remote", "get-url", "origin")
	if err != nil {
		return "", err
	}
	return out, nil
}

func (g *ExecGit) GetAheadBehind(ctx context.Context, path, branch string) (int, int, error) {
	upstream := "origin/" + branch
	// --end-of-options keeps a poisoned ref name from being parsed as a flag.
	out, err := g.run(ctx, path, "rev-list", "--left-right", "--count", "--end-of-options", branch+"..."+upstream)
	if err != nil {
		return 0, 0, err
	}

	parts := strings.Fields(out)
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("unexpected rev-list output: %q", out)
	}

	ahead, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, 0, err
	}
	behind, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, 0, err
	}

	return ahead, behind, nil
}

func (g *ExecGit) GetChanges(ctx context.Context, path string) ([]ChangeInfo, error) {
	// NUL-delimited porcelain preserves arbitrary paths and emits rename entries
	// as separate destination and source paths rather than a display string.
	out, err := g.runRaw(ctx, path, "--no-optional-locks", "status", "--porcelain=v1", "-z", "-uall")
	if err != nil {
		return nil, err
	}
	if out == "" {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	submodulePaths := g.getSubmodulePaths(ctx, path)
	data := []byte(out)
	var changes []ChangeInfo
	for len(data) > 0 {
		i := bytes.IndexByte(data, 0)
		if i < 0 {
			return nil, fmt.Errorf("malformed porcelain status: missing NUL terminator")
		}
		record := data[:i]
		data = data[i+1:]
		if len(record) < 3 {
			continue
		}

		destination := string(record[3:])
		var source string
		if record[0] == 'R' || record[0] == 'C' || record[1] == 'R' || record[1] == 'C' {
			i := bytes.IndexByte(data, 0)
			if i < 0 {
				return nil, fmt.Errorf("malformed porcelain status: missing rename source")
			}
			source = string(data[:i])
			data = data[i+1:]
		}
		changes = append(changes, ChangeInfo{
			Staged:          record[0],
			Unstaged:        record[1],
			SourcePath:      source,
			DestinationPath: destination,
			IsSubmodule:     submodulePaths[destination],
		})
	}
	return changes, nil
}

// GetFileDiff returns the working-tree diff for a changed path. Untracked
// files are compared against /dev/null because ordinary git diff omits them.
func (g *ExecGit) GetFileDiff(ctx context.Context, path, filePath string, isSubmodule bool) (string, error) {
	if isSubmodule {
		return g.runRaw(ctx, path, "diff", "--submodule=log", "HEAD", "--", filePath)
	}
	diff, err := g.runRaw(ctx, path, "diff", "HEAD", "--", filePath)
	if err != nil {
		return "", err
	}
	if diff != "" {
		return diff, nil
	}
	// git diff --no-index exits with status 1 when it finds a difference.
	diff, err = g.runRaw(ctx, path, "diff", "--no-index", "--", "/dev/null", filePath)
	if err != nil && diff == "" {
		return "", err
	}
	return diff, nil
}

func (g *ExecGit) GetStagedDiff(ctx context.Context, path string) (string, error) {
	return g.runRaw(ctx, path, "diff", "--cached")
}

func (g *ExecGit) GetStashes(ctx context.Context, path string) ([]StashInfo, error) {
	out, err := g.run(ctx, path, "stash", "list", "--format=%gd%x09%gs")
	if err != nil {
		return nil, err
	}
	if out == "" {
		return nil, nil
	}
	stashes := make([]StashInfo, 0, strings.Count(out, "\n")+1)
	for _, line := range strings.Split(out, "\n") {
		parts := strings.SplitN(line, "\t", 2)
		if len(parts) != 2 {
			continue
		}
		stashes = append(stashes, StashInfo{Ref: Sanitize(parts[0]), Message: Sanitize(parts[1])})
	}
	return stashes, nil
}

func (g *ExecGit) GetStashDiff(ctx context.Context, path, ref string) (string, error) {
	return g.runRaw(ctx, path, "stash", "show", "-p", "--", ref)
}

func (g *ExecGit) GetBranches(ctx context.Context, path, defaultBranch string) ([]BranchInfo, error) {
	out, err := g.run(ctx, path, "for-each-ref", "--sort=-committerdate", "--format=%(refname:short)\t%(HEAD)\t%(committerdate:short)\t%(subject)", "refs/heads/")
	if err != nil {
		return nil, err
	}

	// The equals form keeps a poisoned ref name from being parsed as an option.
	mergedOut, mergedErr := g.run(ctx, path, "branch", "--merged="+defaultBranch)
	merged := make(map[string]bool)
	if mergedErr == nil {
		for _, line := range strings.Split(mergedOut, "\n") {
			if name := strings.TrimSpace(strings.TrimPrefix(line, "*")); name != "" {
				merged[name] = true
			}
		}
	}

	var branches []BranchInfo
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 4)
		if len(parts) != 4 {
			continue
		}
		branch := BranchInfo{
			Name:        Sanitize(parts[0]),
			IsCurrent:   parts[1] == "*",
			Merged:      merged[parts[0]],
			MergedError: mergedErr,
			LastDate:    Sanitize(parts[2]),
			LastMsg:     Sanitize(parts[3]),
		}
		if parts[0] != defaultBranch {
			comparison, comparisonErr := g.run(ctx, path, "rev-list", "--left-right", "--count", "--end-of-options", defaultBranch+"..."+parts[0])
			if comparisonErr != nil {
				branch.ComparisonError = comparisonErr
			} else if values := strings.Fields(comparison); len(values) == 2 {
				branch.Behind, comparisonErr = strconv.Atoi(values[0])
				if comparisonErr == nil {
					branch.Ahead, comparisonErr = strconv.Atoi(values[1])
				}
				branch.ComparisonError = comparisonErr
			} else {
				branch.ComparisonError = fmt.Errorf("unexpected rev-list output: %q", comparison)
			}
		}
		branches = append(branches, branch)
	}
	return branches, nil
}

// getSubmodulePaths reads .gitmodules and returns a set of submodule paths.
func (g *ExecGit) getSubmodulePaths(ctx context.Context, repoPath string) map[string]bool {
	out, err := g.run(ctx, repoPath, "config", "--file", ".gitmodules", "--get-regexp", "^submodule\\..*\\.path$")
	if err != nil {
		return nil
	}
	paths := make(map[string]bool)
	for _, line := range strings.Split(out, "\n") {
		// Format: "submodule.<name>.path <value>"
		parts := strings.SplitN(line, " ", 2)
		if len(parts) == 2 {
			paths[parts[1]] = true
		}
	}
	return paths
}

// ErrNotWorktree reports a path that Git does not treat as an independent
// worktree, such as a submodule checkout.
var ErrNotWorktree = errors.New("not an independent git worktree")

func (g *ExecGit) GetRepoInfo(ctx context.Context, path string) (RepoInfo, error) {
	name := pathBaseName(path)
	info := RepoInfo{
		Name: name,
		Path: path,
	}

	identity, err := g.resolveIdentity(ctx, path)
	if err != nil {
		info.Status = StatusError
		info.Error = fmt.Errorf("resolve repository: %w", err)
		if errors.Is(err, ErrNotWorktree) {
			return info, err
		}
		return info, nil
	}
	info.CommonGitDir = identity.commonDir
	info.LinkedWorktree = filepath.Clean(identity.gitDir) != filepath.Clean(identity.commonDir)

	// Single command replaces GetBranch + GetAheadBehind + GetChanges
	si, err := g.getStatusInfo(ctx, path)
	if err != nil {
		info.Status = StatusError
		info.Error = fmt.Errorf("get status: %w", err)
		return info, nil
	}
	info.Branch = si.branch
	info.Upstream = si.upstream
	info.Ahead = si.ahead
	info.Behind = si.behind
	info.Changes = si.changes

	info.DefaultBranch = g.detectDefaultBranch(ctx, path, identity.commonDir)
	info.Status = computeStatus(info)
	return info, nil
}

// RefreshStatus re-reads the branch, ahead/behind and change counts of a
// repository already described by GetRepoInfo. Identity and default branch
// cannot change through a fetch, so they are retained rather than re-resolved.
func (g *ExecGit) RefreshStatus(ctx context.Context, repo RepoInfo) (RepoInfo, error) {
	info := repo
	info.Error = nil
	si, err := g.getStatusInfo(ctx, repo.Path)
	if err != nil {
		info.Status = StatusError
		info.Error = fmt.Errorf("get status: %w", err)
		return info, nil
	}
	info.Branch = si.branch
	info.Upstream = si.upstream
	info.Ahead = si.ahead
	info.Behind = si.behind
	info.Changes = si.changes
	info.Status = computeStatus(info)
	return info, nil
}

type repoIdentity struct {
	gitDir    string
	commonDir string
}

// resolveIdentity validates and locates a worktree with one Git process.
// Submodules and directories Git does not recognize are rejected because they
// are not independent Fossor repositories.
func (g *ExecGit) resolveIdentity(ctx context.Context, path string) (repoIdentity, error) {
	// The superproject query prints nothing outside a submodule, so it must stay
	// last for the fixed-position lines before it to remain unambiguous.
	out, err := g.run(ctx, path, "rev-parse", "--is-inside-work-tree", "--path-format=absolute",
		"--git-dir", "--git-common-dir", "--show-superproject-working-tree")
	if err != nil {
		return repoIdentity{}, revParseError(err)
	}
	lines := strings.SplitN(out, "\n", 4)
	if len(lines) >= 2 && !filepath.IsAbs(lines[1]) {
		// Git before 2.31 echoes the unknown --path-format option instead of failing.
		return g.resolveIdentityLegacy(ctx, path)
	}
	return parseIdentity(lines)
}

// resolveIdentityLegacy avoids --path-format, resolving the common dir, which
// older Git prints relative to the worktree, to the same canonical form as
// --absolute-git-dir so the two remain comparable.
func (g *ExecGit) resolveIdentityLegacy(ctx context.Context, path string) (repoIdentity, error) {
	out, err := g.run(ctx, path, "rev-parse", "--is-inside-work-tree", "--absolute-git-dir",
		"--git-common-dir", "--show-superproject-working-tree")
	if err != nil {
		return repoIdentity{}, revParseError(err)
	}
	lines := strings.SplitN(out, "\n", 4)
	if len(lines) >= 3 && !filepath.IsAbs(lines[2]) {
		lines[2] = filepath.Join(path, lines[2])
		if resolved, err := filepath.EvalSymlinks(lines[2]); err == nil {
			lines[2] = resolved
		}
	}
	return parseIdentity(lines)
}

func parseIdentity(lines []string) (repoIdentity, error) {
	if len(lines) < 3 || lines[0] != "true" || (len(lines) == 4 && lines[3] != "") {
		return repoIdentity{}, ErrNotWorktree
	}
	return repoIdentity{gitDir: lines[1], commonDir: lines[2]}, nil
}

// notWorktreeMessages are the rev-parse failures that mean Git does not
// recognize the directory. Git 2.56 reports a .git file pointing at a missing
// directory as "gitfile does not point to a valid repository" where earlier
// versions said "not a git repository".
var notWorktreeMessages = []string{
	"not a git repository",
	"gitfile does not point to a valid repository",
}

// revParseError classifies a directory Git does not recognize, such as an empty
// or dangling .git, as ErrNotWorktree; other failures remain visible errors.
func revParseError(err error) error {
	msg := err.Error()
	for _, m := range notWorktreeMessages {
		if strings.Contains(msg, m) {
			return fmt.Errorf("%w: %w", ErrNotWorktree, err)
		}
	}
	return err
}

func (g *ExecGit) commonGitDir(ctx context.Context, path string) (string, error) {
	return g.run(ctx, path, "rev-parse", "--path-format=absolute", "--git-common-dir")
}

type statusInfo struct {
	branch   string
	upstream string
	ahead    int
	behind   int
	changes  int
}

// getStatusInfo runs a single git command to get branch, upstream, ahead/behind,
// and change count.
func (g *ExecGit) getStatusInfo(ctx context.Context, path string) (statusInfo, error) {
	// Background status must not take index.lock away from the user's own Git.
	out, err := g.run(ctx, path, "--no-optional-locks", "status", "--porcelain=v2", "--branch")
	if err != nil {
		return statusInfo{}, err
	}
	return parseStatusInfo(out), nil
}

// parseStatusInfo reads `git status --porcelain=v2 --branch` output.
func parseStatusInfo(out string) statusInfo {
	var r statusInfo
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		switch {
		case strings.HasPrefix(line, "# branch.head "):
			r.branch = line[len("# branch.head "):]
		case strings.HasPrefix(line, "# branch.upstream "):
			r.upstream = line[len("# branch.upstream "):]
		case strings.HasPrefix(line, "# branch.ab "):
			// Format: # branch.ab +N -M
			parts := strings.Fields(line)
			if len(parts) >= 4 {
				r.ahead, _ = strconv.Atoi(parts[2][1:])  // skip '+'
				r.behind, _ = strconv.Atoi(parts[3][1:]) // skip '-'
			}
		case line[0] != '#':
			r.changes++
		}
	}

	return r
}

func (g *ExecGit) GetLog(ctx context.Context, path string, n int) ([]CommitInfo, error) {
	format := "%H%n%h%n%an%n%aI%n%s"
	out, err := g.run(ctx, path, "log", fmt.Sprintf("-%d", n), fmt.Sprintf("--format=%s", format))
	if err != nil {
		return nil, err
	}
	if out == "" {
		return nil, nil
	}

	lines := strings.Split(out, "\n")
	var commits []CommitInfo
	for i := 0; i+4 < len(lines); i += 5 {
		date, _ := time.Parse(time.RFC3339, lines[i+3])
		commits = append(commits, CommitInfo{
			Hash:    lines[i],
			Short:   lines[i+1],
			Author:  lines[i+2],
			Date:    date,
			Subject: lines[i+4],
		})
	}
	return commits, nil
}

func (g *ExecGit) Fetch(ctx context.Context, path string) error {
	_, err := g.run(ctx, path, "fetch", "--prune")
	return err
}

func (g *ExecGit) FetchRemote(ctx context.Context, path, remote string) error {
	// Remote names come from the repository's config; -- keeps them from being options.
	_, err := g.run(ctx, path, slices.Concat(stallOptions, []string{"fetch", "--prune", "--", remote})...)
	return err
}

// ErrNoSuchRemote reports a remote name that the repository does not configure.
var ErrNoSuchRemote = errors.New("no such remote")

// RemoteURL applies url.<base>.insteadOf, so the URL names the host contacted.
func (g *ExecGit) RemoteURL(ctx context.Context, path, remote string) (string, error) {
	out, err := g.run(ctx, path, "remote", "get-url", "--", remote)
	if err != nil {
		// Git before 2.30 has no distinct exit status, only the message.
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 2 || strings.Contains(err.Error(), "No such remote") {
			return "", fmt.Errorf("%w: %w", ErrNoSuchRemote, err)
		}
		return "", err
	}
	return out, nil
}

func (g *ExecGit) RemoteConfig(ctx context.Context, path string) (RemoteConfig, error) {
	out, err := g.runRaw(ctx, path, "config", "--null", "--get-regexp", `^(remote\..*\..*|branch\..*\.remote)$`)
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return RemoteConfig{}, nil // no key matches
		}
		return RemoteConfig{}, err
	}
	return parseRemoteConfig(out), nil
}

func (g *ExecGit) Pull(ctx context.Context, path string) (string, error) {
	return g.run(ctx, path, "pull")
}

func (g *ExecGit) Push(ctx context.Context, path string) (string, error) {
	return g.run(ctx, path, "push")
}

func (g *ExecGit) RunCommand(ctx context.Context, path string, args ...string) (string, error) {
	return g.run(ctx, path, args...)
}

func (g *ExecGit) SwitchBranch(ctx context.Context, path, branch string) (string, error) {
	// `--` separator: branch is repo-controlled when called from
	// switchDefault* with r.DefaultBranch derived from refs/remotes/origin/HEAD.
	return g.run(ctx, path, "switch", "--", branch)
}

func (g *ExecGit) RunShellCommand(ctx context.Context, dir string, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = gitexec.Environ() // name may be or run Git

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s: %w", strings.TrimSpace(stderr.String()), err)
	}
	return strings.TrimSpace(stdout.String()), nil
}

func computeStatus(info RepoInfo) RepoStatus {
	if info.Branch != info.DefaultBranch {
		return StatusNonDefault
	}
	if info.Ahead > 0 && info.Behind > 0 {
		return StatusDiverged
	}
	if info.Ahead > 0 {
		return StatusAhead
	}
	if info.Behind > 0 {
		return StatusBehind
	}
	if info.Changes > 0 {
		return StatusDirty
	}
	return StatusUpToDate
}

func pathBaseName(path string) string {
	// Trim trailing slashes then find last component
	path = strings.TrimRight(path, "/\\")
	if i := strings.LastIndexAny(path, "/\\"); i >= 0 {
		return path[i+1:]
	}
	return path
}
