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
	"strconv"
	"strings"
	"time"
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
	GetFileDiff(ctx context.Context, path string, change ChangeInfo) (Diff, error)
	GetStagedDiff(ctx context.Context, path string) (Diff, error)
	GetStashes(ctx context.Context, path string) ([]StashInfo, error)
	GetStashDiff(ctx context.Context, path, commit string) (Diff, error)
	PopStash(ctx context.Context, path, commit string) error
	DropStash(ctx context.Context, path, commit string) error
	GetBranches(ctx context.Context, path, defaultBranch string) ([]BranchInfo, error)
	GetLog(ctx context.Context, path string, n int) ([]CommitInfo, error)
	Fetch(ctx context.Context, path string) error
	Pull(ctx context.Context, path string) (string, error)
	Push(ctx context.Context, path string) (string, error)
	RunCommand(ctx context.Context, path string, args ...string) (string, error)
	RunLocal(ctx context.Context, path string, args ...string) (LocalOutput, error)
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
func Command(path string, args ...string) *exec.Cmd {
	return exec.Command("git", append([]string{"-C", path}, args...)...)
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
	return runGitRawOnce(ctx, path, args...)
}

// BackgroundRemoteTimeout bounds remote operations nobody explicitly asked
// for, so an unresponsive remote cannot leave a refresh pending forever.
// User-initiated fetch, pull and push are never cut short.
const BackgroundRemoteTimeout = 2 * time.Minute

func runGitRawOnce(ctx context.Context, path string, args ...string) (string, error) {
	var stdout bytes.Buffer
	err := runGitTo(ctx, &stdout, path, args...)
	return stdout.String(), err
}

// runGitTo runs Git in the background with its standard output sent to stdout.
func runGitTo(ctx context.Context, stdout io.Writer, path string, args ...string) error {
	allArgs := append([]string{"-C", path}, args...)
	cmd := exec.CommandContext(ctx, "git", allArgs...)
	// Fail rather than prompt for credentials underneath the TUI.
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	detach(cmd)
	// Do not wait indefinitely for descendants that inherited the output pipes.
	cmd.WaitDelay = time.Second

	var stderr bytes.Buffer
	cmd.Stdout = stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState.Success() {
		err = nil
	}
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("git %s timed out: %w", args[0], ctx.Err())
		}
		return fmt.Errorf("%s: %w", strings.TrimSpace(stderr.String()), err)
	}
	return nil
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
	ctx, cancel := context.WithTimeout(ctx, BackgroundRemoteTimeout)
	defer cancel()
	out, err := g.run(ctx, path, "ls-remote", "--symref", "origin", "HEAD")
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

// GetFileDiff returns the raw diff between HEAD and the working tree for a
// changed path, covering both endpoints of a rename. An empty diff with a nil
// error means there is nothing to show; a large one is truncated. When ctx ends
// first, the error wraps ctx.Err().
func (g *ExecGit) GetFileDiff(ctx context.Context, path string, change ChangeInfo) (Diff, error) {
	var diff Diff
	var err error
	if change.isUntracked() && !change.IsSubmodule {
		diff, err = g.untrackedDiff(ctx, path, change.DestinationPath)
	} else {
		diff, err = g.trackedDiff(ctx, path, change)
	}
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			// A killed process reports only its signal.
			return Diff{}, fmt.Errorf("git diff: %w", ctxErr)
		}
		return Diff{}, err
	}
	return diff, nil
}

func (g *ExecGit) trackedDiff(ctx context.Context, path string, change ChangeInfo) (Diff, error) {
	diffAgainst := func(base string) (Diff, error) {
		args := []string{"diff"}
		if change.IsSubmodule {
			args = append(args, "--submodule=log")
		}
		args = append(args, base, "--")
		for _, p := range change.Pathspecs() {
			// `--` only ends option parsing; without the magic prefix Git would
			// still expand glob and magic characters in the name.
			args = append(args, ":(literal)"+p)
		}
		return g.runDiff(ctx, path, args...)
	}

	diff, err := diffAgainst("HEAD")
	if err == nil {
		return diff, nil
	}
	if _, headErr := g.run(ctx, path, "rev-parse", "--verify", "--quiet", "HEAD"); headErr == nil {
		return Diff{}, err
	}
	// Before the first commit everything is new relative to the empty tree. Its
	// ID depends on the repository's hash algorithm; stdin is empty here.
	emptyTree, treeErr := g.run(ctx, path, "hash-object", "-t", "tree", "--stdin")
	if treeErr != nil {
		return Diff{}, err
	}
	return diffAgainst(emptyTree)
}

// untrackedDiff compares a file against /dev/null, because ordinary git diff
// omits untracked files. Unlike tracked diffs it takes a plain path, not a
// pathspec.
func (g *ExecGit) untrackedDiff(ctx context.Context, path, file string) (Diff, error) {
	// Git cannot compare /dev/null with a directory. Status lists one only for a
	// nested repository or a symlink to a directory; neither has a diff to show.
	if info, err := os.Stat(filepath.Join(path, file)); err == nil && info.IsDir() {
		return Diff{}, nil
	}
	if file == "-" {
		file = "./-" // a bare dash means stdin
	}
	diff, err := g.runDiff(ctx, path, "diff", "--no-index", "--", "/dev/null", file)
	// Exit status 1 means "differences found", but also "could not access", which
	// prints no diff.
	var exitErr *exec.ExitError
	if diff.Text != "" && errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return diff, nil
	}
	return diff, err
}

func (g *ExecGit) GetStagedDiff(ctx context.Context, path string) (Diff, error) {
	return g.runDiff(ctx, path, "diff", "--cached")
}

func (g *ExecGit) GetStashes(ctx context.Context, path string) ([]StashInfo, error) {
	out, err := g.run(ctx, path, "stash", "list", "--format=%H%x09%gd%x09%gs")
	if err != nil {
		return nil, err
	}
	if out == "" {
		return nil, nil
	}
	stashes := make([]StashInfo, 0, strings.Count(out, "\n")+1)
	for _, line := range strings.Split(out, "\n") {
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) != 3 {
			continue
		}
		stashes = append(stashes, StashInfo{Commit: parts[0], Ref: Sanitize(parts[1]), Message: Sanitize(parts[2])})
	}
	return stashes, nil
}

// GetStashDiff returns the diff of the stash with the given commit.
func (g *ExecGit) GetStashDiff(ctx context.Context, path, commit string) (Diff, error) {
	return g.runDiff(ctx, path, "stash", "show", "-p", "--", commit)
}

func (g *ExecGit) GetBranches(ctx context.Context, path, defaultBranch string) ([]BranchInfo, error) {
	out, err := g.run(ctx, path, "for-each-ref", "--sort=-committerdate", "--format=%(refname:short)\t%(HEAD)\t%(committerdate:short)\t%(subject)", "refs/heads/")
	if err != nil {
		return nil, err
	}

	// Not `git branch --merged`: it decorates names, for example with "+" when
	// another worktree has the branch checked out. The equals form keeps a
	// poisoned ref name from being parsed as an option.
	mergedOut, mergedErr := g.run(ctx, path, "for-each-ref", "--merged="+defaultBranch, "--format=%(refname:short)", "refs/heads/")
	merged := make(map[string]bool)
	if mergedErr == nil {
		for _, line := range strings.Split(mergedOut, "\n") {
			merged[line] = true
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

// getStatusInfo runs a single git command to get branch, ahead/behind, and change count.
func (g *ExecGit) getStatusInfo(ctx context.Context, path string) (struct {
	branch  string
	ahead   int
	behind  int
	changes int
}, error) {
	type result struct {
		branch  string
		ahead   int
		behind  int
		changes int
	}

	// Background status must not take index.lock away from the user's own Git.
	out, err := g.run(ctx, path, "--no-optional-locks", "status", "--porcelain=v2", "--branch")
	if err != nil {
		return result{}, err
	}

	var r result
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		switch {
		case strings.HasPrefix(line, "# branch.head "):
			r.branch = line[len("# branch.head "):]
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

	return r, nil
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
