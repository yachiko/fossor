package git

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

const (
	localBranches = "refs/heads/"
	originRefs    = "refs/remotes/origin/"

	// branchFormat is followed by one more field and the subject, which comes
	// last because it is free text. No field can contain NUL.
	branchFormat = "--format=%(refname)%00%(HEAD)%00%(committerdate:short)%00"
)

// GetBranches lists the local branches, the most recently committed first, and
// compares each with the default branch: the local one, or origin's when there
// is no local one. Without either, the list is still returned and every branch
// has a ComparisonError.
func (g *ExecGit) GetBranches(ctx context.Context, path, defaultBranch string) ([]BranchInfo, error) {
	if isPlainBranchName(defaultBranch) {
		for _, prefix := range []string{localBranches, originRefs} {
			if g.noAheadBehind.Load() {
				break
			}
			branches, err := g.branchesComparedTo(ctx, path, prefix+defaultBranch)
			if err == nil {
				return branches, nil
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			// One unusable base fails the whole command. So does a Git that does
			// not know the field; only then does the message repeat the field,
			// whatever language it is in.
			if strings.Contains(err.Error(), aheadBehindField(prefix+defaultBranch)) {
				g.noAheadBehind.Store(true)
			}
		}
	}
	return g.branchesComparedInGo(ctx, path, defaultBranch)
}

// isPlainBranchName reports whether name can be put into a for-each-ref format.
// A parenthesis, legal in a branch name, would end the field and cannot be
// escaped. The other characters are not legal, but the name may come from a
// tampered file, and Git would evaluate them as a revision expression.
func isPlainBranchName(name string) bool {
	return name != "" && !strings.ContainsAny(name, ")\x00~^:") && !strings.Contains(name, "@{")
}

func aheadBehindField(base string) string { return "ahead-behind:" + base }

// branchesComparedTo needs one process, but Git 2.41 and an existing base ref.
func (g *ExecGit) branchesComparedTo(ctx context.Context, path, base string) ([]BranchInfo, error) {
	out, err := g.run(ctx, path, "for-each-ref", "--sort=-committerdate",
		branchFormat+"%("+aheadBehindField(base)+")%00%(subject)", localBranches)
	if err != nil {
		return nil, err
	}
	var branches []BranchInfo
	for _, r := range parseBranchRecords(out) {
		b := r.info
		ahead, behind, ok := strings.Cut(r.extra, " ")
		if ok {
			b.Ahead, err = strconv.Atoi(ahead)
			if err == nil {
				b.Behind, err = strconv.Atoi(behind)
			}
		}
		if !ok || err != nil {
			b.ComparisonError = fmt.Errorf("unexpected ahead-behind output: %q", r.extra)
		}
		b.Merged = b.ComparisonError == nil && b.Ahead == 0
		branches = append(branches, b)
	}
	return branches, nil
}

// branchesComparedInGo gives the same result as branchesComparedTo with any
// Git, any default branch name and no base at all, in at most three processes.
func (g *ExecGit) branchesComparedInGo(ctx context.Context, path, defaultBranch string) ([]BranchInfo, error) {
	args := []string{"for-each-ref", "--sort=-committerdate", branchFormat + "%(objectname)%00%(subject)", localBranches}
	if !strings.Contains(defaultBranch, "\x00") { // cannot be passed to a process
		args = append(args, originRefs+defaultBranch)
	}
	out, err := g.run(ctx, path, args...)
	if err != nil {
		return nil, err
	}

	var branches []BranchInfo
	var tips []string
	var localBase, originBase string
	for _, r := range parseBranchRecords(out) {
		switch r.ref {
		case localBranches + defaultBranch:
			localBase = r.extra
		case originRefs + defaultBranch:
			originBase = r.extra
		}
		if strings.HasPrefix(r.ref, localBranches) {
			branches = append(branches, r.info)
			tips = append(tips, r.extra)
		}
	}
	if len(branches) == 0 {
		return nil, nil
	}

	base := localBase
	if base == "" {
		base = originBase
	}
	var ahead, behind []int
	if base == "" {
		err = fmt.Errorf("default branch %q not found", defaultBranch)
	} else {
		ahead, behind, err = g.countAheadBehind(ctx, path, base, tips)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	for i := range branches {
		if err != nil {
			branches[i].ComparisonError = err
			continue
		}
		branches[i].Ahead, branches[i].Behind = ahead[i], behind[i]
		branches[i].Merged = ahead[i] == 0
	}
	return branches, nil
}

type branchRecord struct {
	ref   string
	extra string // the field between branchFormat and the subject
	info  BranchInfo
}

func parseBranchRecords(out string) []branchRecord {
	var records []branchRecord
	for line := range strings.SplitSeq(out, "\n") {
		parts := strings.SplitN(line, "\x00", 5)
		if len(parts) != 5 {
			continue
		}
		records = append(records, branchRecord{
			ref:   parts[0],
			extra: parts[3],
			info: BranchInfo{
				// Not refname:short, which is "heads/x" when a tag x exists.
				Name:      Sanitize(strings.TrimPrefix(parts[0], localBranches)),
				IsCurrent: parts[1] == "*",
				LastDate:  Sanitize(parts[2]),
				LastMsg:   Sanitize(parts[4]),
			},
		})
	}
	return records
}

// countAheadBehind counts, for each tip, the commits that only it contains and
// those that only base contains. All arguments are object IDs.
func (g *ExecGit) countAheadBehind(ctx context.Context, path, base string, tips []string) (ahead, behind []int, err error) {
	heads := []string{base}
	members := map[string][]int{base: {0}} // commit -> heads that point at it
	for i, tip := range tips {
		if members[tip] == nil {
			heads = append(heads, tip)
		}
		members[tip] = append(members[tip], i+1)
	}

	args := append([]string{"rev-list", "--topo-order", "--parents"}, heads...)
	// History that all heads share adds to no count. Without a common ancestor
	// this fails, and everything is listed.
	if shared, err := g.run(ctx, path, append([]string{"merge-base", "--octopus"}, heads...)...); err == nil && shared != "" {
		args = append(args, "^"+shared)
	}
	out, err := g.run(ctx, path, append(args, "--")...)
	if err != nil {
		return nil, nil, err
	}

	// Each commit gets the set of heads that contain it: bit 0 is base, bit i+1
	// is tips[i]. Children are listed before their parents, so a set is complete
	// when its commit is reached.
	words := len(tips)/64 + 1
	reachedBy := make(map[string][]uint64)
	setOf := func(commit string) []uint64 {
		set := reachedBy[commit]
		if set == nil {
			set = make([]uint64, words)
			reachedBy[commit] = set
		}
		return set
	}
	for commit, indexes := range members {
		for _, i := range indexes {
			setOf(commit)[i/64] |= 1 << (i % 64)
		}
	}
	ahead, behind = make([]int, len(tips)), make([]int, len(tips))
	for line := range strings.SplitSeq(out, "\n") {
		commits := strings.Fields(line)
		if len(commits) == 0 {
			continue
		}
		set := setOf(commits[0])
		delete(reachedBy, commits[0])
		for _, parent := range commits[1:] {
			parentSet := setOf(parent)
			for w := range set {
				parentSet[w] |= set[w]
			}
		}
		inBase := set[0]&1 != 0
		for i := range tips {
			inTip := set[(i+1)/64]&(1<<((i+1)%64)) != 0
			switch {
			case inTip && !inBase:
				ahead[i]++
			case inBase && !inTip:
				behind[i]++
			}
		}
	}
	return ahead, behind, nil
}
