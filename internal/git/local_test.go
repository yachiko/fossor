package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestRunLocalReturnsOutput(t *testing.T) {
	r := newDiffRepo(t)
	r.write("a b.txt", "x\n")
	if out, err := r.g.RunLocal(context.Background(), r.dir, "add", "-A"); err != nil || out.Summary() != "" {
		t.Errorf("add: %+v, %v", out, err)
	}
	r.git("commit", "-m", "x")
	out, err := r.g.RunLocal(context.Background(), r.dir, "switch", "-c", "side")
	if err != nil || out.Summary() != "Switched to a new branch 'side'" {
		t.Errorf("summary = %q, err = %v", out.Summary(), err)
	}
}

func TestRunLocalFailureCarriesGitsMessage(t *testing.T) {
	r := newDiffRepo(t)
	_, err := r.g.RunLocal(context.Background(), r.dir, "switch", "--", "nope")
	var failed *CommandError
	var exit *exec.ExitError
	if !errors.As(err, &failed) || !errors.As(err, &exit) {
		t.Fatalf("err = %#v, want a CommandError wrapping the exit status", err)
	}
	if got := err.Error(); got != "fatal: invalid reference: nope" {
		t.Errorf("message = %q", got)
	}
}

func TestRunLocalFailureWithoutMessageKeepsExitStatus(t *testing.T) {
	r := newDiffRepo(t)
	if _, err := r.g.RunLocal(context.Background(), r.dir, "config", "--get", "no.such"); err == nil || err.Error() != "exit status 1" {
		t.Errorf("err = %v", err)
	}
}

func TestRunLocalReportsLock(t *testing.T) {
	r := newDiffRepo(t)
	r.write(".git/index.lock", "")
	if _, err := r.g.RunLocal(context.Background(), r.dir, "add", "-A"); err == nil || !LooksLikeLockError(err.Error()) {
		t.Errorf("err = %v, want a lock error", err)
	}
}

func TestPopConflictIsExplained(t *testing.T) {
	r, commits := newStashRepo(t)
	r.write("file.txt", "committed\n")
	r.commitAll()
	err := r.g.PopStash(context.Background(), r.dir, commits["second"])
	if err == nil || !strings.Contains(err.Error(), "stash kept: CONFLICT (content)") {
		t.Errorf("err = %v", err)
	}
}

func TestErrorLines(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		limit      int
		want       []string
		omitted    int
	}{
		{"one line", "exit status 1", 4, []string{"exit status 1"}, 0},
		{"blank lines and indent", "error: a:\r\n\n\tfile\n\nAborting\n", 4, []string{"error: a:", "\tfile", "Aborting"}, 0},
		{"error before noise", "noise 1\nnoise 2\nhint: h\nfatal: f\nnoise 3", 3, []string{"noise 1", "hint: h", "fatal: f"}, 2},
		{"progress", "Rebasing (1/2)\rRebasing (2/2)\rerror: x\nhint: y", 4, []string{"error: x", "hint: y"}, 0},
		{"empty", "", 4, nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, omitted := ErrorLines(errors.New(tc.text), tc.limit)
			if !slices.Equal(got, tc.want) || omitted != tc.omitted {
				t.Errorf("= %q, %d; want %q, %d", got, omitted, tc.want, tc.omitted)
			}
		})
	}
}

func TestSummarySkipsHeadings(t *testing.T) {
	for want, out := range map[string]LocalOutput{
		"":                         {Stdout: "Unstaged changes after reset:\nM\tf\n"},
		"Switched to branch 'x'":   {Stdout: "M\tf\n", Stderr: "Switched to branch 'x'\n"},
		"HEAD is now at abc thing": {Stdout: "\nHEAD is now at abc thing\n"},
	} {
		if got := out.Summary(); got != want {
			t.Errorf("summary = %q, want %q", got, want)
		}
	}
}

// Diffs are loaded while local actions run, so they must not take index.lock.
func TestDiffLeavesTheIndexAlone(t *testing.T) {
	r := newDiffRepo(t)
	r.write("file.txt", "a\n")
	r.commitAll()
	index := filepath.Join(r.dir, ".git", "index")
	r.write("file.txt", "a\n") // same content, other timestamps
	before, err := os.Stat(index)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.g.GetFileDiff(context.Background(), r.dir, ChangeInfo{Staged: ' ', Unstaged: 'M', DestinationPath: "file.txt"}); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(index)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) {
		t.Error("the diff replaced the index")
	}
}
