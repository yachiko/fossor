package git

import (
	"strings"
	"time"
)

// RepoStatus represents the high-level status of a repository.
type RepoStatus int

const (
	StatusUnknown    RepoStatus = iota
	StatusUpToDate              // on default branch, no ahead/behind, no changes
	StatusAhead                 // ahead of remote
	StatusBehind                // behind remote
	StatusDiverged              // both ahead and behind
	StatusNonDefault            // on a non-default branch
	StatusDirty                 // has uncommitted changes on default branch
	StatusError                 // something went wrong
)

func (s RepoStatus) String() string {
	switch s {
	case StatusUpToDate:
		return "Up to date"
	case StatusAhead:
		return "Ahead"
	case StatusBehind:
		return "Behind"
	case StatusDiverged:
		return "Diverged"
	case StatusNonDefault:
		return "Non-default"
	case StatusDirty:
		return "Dirty"
	case StatusError:
		return "Error"
	default:
		return "Unknown"
	}
}

// RepoInfo holds all the information about a single repository.
type RepoInfo struct {
	Name          string
	Path          string
	Branch        string
	DefaultBranch string
	Remote        string
	// Upstream is the checked-out branch's upstream as Git abbreviates it, such
	// as "origin/main". It is empty without one, including on a detached HEAD.
	Upstream string
	Ahead    int
	Behind   int
	Changes  int
	Status   RepoStatus
	Error    error
	// CommonGitDir identifies all checkouts that share refs and remotes.
	CommonGitDir   string
	LinkedWorktree bool
	// DefaultBranchCheckedAt records when DefaultBranch was last confirmed
	// against the remote, so discovery can skip the network query while fresh.
	DefaultBranchCheckedAt time.Time
	// LastFetchedAt is when discovery last started a successful fetch covering
	// this checkout, and LastFetchedRemote is the remote it contacted. Fetches
	// made by the user, in Fossor or elsewhere, are not recorded.
	LastFetchedAt     time.Time
	LastFetchedRemote string
}

// CoordinatorKey identifies the shared git state that remote operations must
// serialize. Repositories without resolved metadata retain path-level safety.
func (r RepoInfo) CoordinatorKey() string {
	if r.CommonGitDir != "" {
		return r.CommonGitDir
	}
	return r.Path
}

// fetchRemote names the remote that background fetches in this checkout contact,
// derived from Upstream to avoid another Git process:
//   - The remote is the text before the first "/". If no remote has that name,
//     resolveRemote asks Git. Remotes whose names contain "/" are still grouped
//     by their first segment, so two of them may be confused.
//   - Without an upstream it is origin, even where a bare `git fetch` would fall
//     back to a repository's only remote: no count in the row depends on it.
//   - An upstream without "/" is a local branch. Its remote is ".", the repository
//     itself, so this must not count as having fetched origin.
func (r RepoInfo) fetchRemote() string {
	if r.Upstream == "" {
		return "origin"
	}
	remote, _, ok := strings.Cut(r.Upstream, "/")
	if !ok {
		return "."
	}
	return remote
}

// CommitInfo represents a single commit.
type CommitInfo struct {
	Hash    string
	Short   string
	Author  string
	Date    time.Time
	Subject string
}

// ChangeInfo represents a file change from git status.
type ChangeInfo struct {
	Staged          byte   // first char of porcelain status
	Unstaged        byte   // second char of porcelain status
	SourcePath      string // raw pre-rename path; empty unless this is a rename/copy
	DestinationPath string // raw current path; the primary path for single-path operations
	IsSubmodule     bool
}

// Pathspecs returns raw paths affected by this change. Renames and copies need
// both endpoints so selected-file operations do not leave half the change behind.
func (c ChangeInfo) Pathspecs() []string {
	if c.SourcePath == "" {
		return []string{c.DestinationPath}
	}
	return []string{c.SourcePath, c.DestinationPath}
}

// StashInfo describes one entry in the stash reflog.
type StashInfo struct {
	Ref     string
	Message string
}

// BranchInfo describes a local branch and its relationship to the default
// branch. A comparison error makes only that comparison unavailable; the rest
// of the branch list remains usable.
type BranchInfo struct {
	Name            string
	IsCurrent       bool
	Merged          bool
	MergedError     error
	LastDate        string
	LastMsg         string
	Ahead           int
	Behind          int
	ComparisonError error
}
