package mainscreen

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/yachiko/fossor/internal/gittest"
)

// The opened program shows the selected repository's name to the user, so Git
// commands it runs must not act on the one that GIT_DIR names.
func TestOpenCommandIgnoresInheritedRepository(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("relies on a POSIX shell script")
	}
	victim := gittest.NewVictim(t)
	repo := t.TempDir()
	gittest.Init(t, repo)
	want := gittest.Run(t, repo, "rev-parse", "--show-toplevel")
	script := filepath.Join(t.TempDir(), "open.sh")
	if err := os.WriteFile(script, []byte("cd \"$2\" && git config fossor.opened \"$1\" && git rev-parse --show-toplevel\n"), 0644); err != nil {
		t.Fatal(err)
	}

	victim.Hijack(t)
	out, err := openCommand("sh "+script+" yes", repo).Output()
	if err != nil || string(out) != want+"\n" {
		t.Errorf("open command works on %q, %v; want %q", out, err, want)
	}
	if got, err := gittest.Command(repo, "config", "--local", "--get", "fossor.opened").Output(); err != nil || string(got) != "yes\n" {
		t.Errorf("fossor.opened = %q, %v in the selected repository; want yes", got, err)
	}
	victim.AssertUntouched(t)
}

func TestBlankOpenCommand(t *testing.T) {
	if cmd := openCommand("  ", "/repo"); cmd != nil {
		t.Errorf("openCommand = %v, want nil", cmd)
	}
}
