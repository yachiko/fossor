package git

import "time"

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
	Ahead         int
	Behind        int
	Changes       int
	Status        RepoStatus
	Error         error
	// CommonGitDir identifies all checkouts that share refs and remotes.
	CommonGitDir   string
	LinkedWorktree bool
	// DefaultBranchCheckedAt records when DefaultBranch was last confirmed
	// against the remote, so discovery can skip the network query while fresh.
	DefaultBranchCheckedAt time.Time
}

// CoordinatorKey identifies the shared git state that remote operations must
// serialize. Repositories without resolved metadata retain path-level safety.
func (r RepoInfo) CoordinatorKey() string {
	if r.CommonGitDir != "" {
		return r.CommonGitDir
	}
	return r.Path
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
	// IsSubmodule is set for every nested repository that is in the index or the
	// working tree, whether or not .gitmodules mentions it.
	IsSubmodule bool
}

// Pathspecs returns raw paths affected by this change. Renames and copies need
// both endpoints so selected-file operations do not leave half the change behind.
func (c ChangeInfo) Pathspecs() []string {
	if c.SourcePath == "" {
		return []string{c.DestinationPath}
	}
	return []string{c.SourcePath, c.DestinationPath}
}

// isUntracked accepts the marker in either column, as the UI does.
func (c ChangeInfo) isUntracked() bool {
	return c.Staged == '?' || c.Unstaged == '?'
}

// StashInfo describes one entry in the stash reflog.
type StashInfo struct {
	Commit  string // object ID of the stash commit; identifies the stash
	Ref     string // stash@{n}, its position when the list was read; for display only
	Message string
}

// BranchInfo describes a local branch and its relationship to the default
// branch. With a ComparisonError, Ahead, Behind and Merged are unavailable; the
// rest of the branch list remains usable.
type BranchInfo struct {
	// Name is the raw name, like paths in ChangeInfo: it is passed to Git. It may
	// contain C1 controls and malformed UTF-8, so Sanitize it for display only.
	Name            string
	IsCurrent       bool
	Merged          bool // everything in it is also in the default branch
	LastDate        string
	LastMsg         string
	Ahead           int
	Behind          int
	ComparisonError error
}
