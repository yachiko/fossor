package git

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/yachiko/fossor/internal/gittest"
)

// setDebugHome gives the debug log a temporary home directory.
func setDebugHome(t testing.TB, level string) (logPath string) {
	t.Helper()
	gittest.SetHome(t)
	t.Setenv("FOSSOR_DEBUG", level)
	dir, err := cacheDir()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, debugLogName)
}

func readLines(t testing.TB, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) == 0 {
		return nil
	}
	if data[len(data)-1] != '\n' {
		t.Error("the log ends in a partial line")
	}
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

func expectMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); runtime.GOOS != "windows" && got != want {
		t.Errorf("mode of %s = %o, want %o", filepath.Base(path), got, want)
	}
}

func TestDebugLogDisabledCreatesNothing(t *testing.T) {
	for _, level := range []string{"", "0", "true"} {
		path := setDebugHome(t, level)
		stop := StartDebugLog()
		debugLog("message")
		stop()
		if _, err := os.Stat(filepath.Dir(filepath.Dir(path))); !os.IsNotExist(err) {
			t.Errorf("FOSSOR_DEBUG=%q: cache directory: %v, want none", level, err)
		}
	}
}

func TestDebugLogModesAndStop(t *testing.T) {
	path := setDebugHome(t, "1")
	stop := StartDebugLog()
	debugLog("two\nlines \x1b[31m")
	if got := readLines(t, path); len(got) != 1 || !strings.HasSuffix(got[0], " two?lines ?[31m") {
		t.Errorf("log = %q, want one sanitized line before stop", got)
	}
	expectMode(t, path, 0600)
	expectMode(t, filepath.Dir(path), 0700)

	stop()
	debugLog("late")
	if got := readLines(t, path); len(got) != 1 {
		t.Errorf("log after stop = %q, want it unchanged", got)
	}
}

func TestDebugLogRotation(t *testing.T) {
	path := setDebugHome(t, "1")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	run := func(size int64) {
		t.Helper()
		if err := os.WriteFile(path, []byte("old\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(path, size); err != nil {
			t.Fatal(err)
		}
		stop := StartDebugLog()
		debugLog("new")
		stop()
	}

	run(4)
	if got := readLines(t, path); len(got) != 2 {
		t.Errorf("small log = %q, want it appended to", got)
	}
	if _, err := os.Stat(path + ".1"); !os.IsNotExist(err) {
		t.Errorf("small log was rotated: %v", err)
	}
	expectMode(t, path, 0600)

	for _, size := range []int64{maxDebugLogSize + 1, maxDebugLogSize + 2} { // the second replaces the first
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		run(size)
		if got := readLines(t, path); len(got) != 1 {
			t.Errorf("log after rotation has %d lines, want 1", len(got))
		}
		info, err := os.Stat(path + ".1")
		if err != nil || info.Size() != size {
			t.Errorf("rotated log = %v, %v; want %d bytes", info, err, size)
		}
		expectMode(t, path, 0600)
		expectMode(t, path+".1", 0600)
	}
}

func TestDebugLogConcurrentWritersDoNotInterleave(t *testing.T) {
	const writers, lines = 32, 200
	path := setDebugHome(t, "1")
	stop := StartDebugLog()
	log := activeDebugLog.Load()
	var wg sync.WaitGroup
	for w := range writers {
		wg.Go(func() {
			text := strings.Repeat(string(rune('a'+w%26)), 50+w)
			for i := range lines {
				log.write(fmt.Appendf(nil, "%d %d %s", w, i, text))
			}
		})
	}
	wg.Wait()
	stop()

	got := readLines(t, path)
	if len(got) != writers*lines {
		t.Fatalf("lines = %d, want %d", len(got), writers*lines)
	}
	next := make([]int, writers)
	for _, line := range got {
		var w, i int
		var text string
		_, rest, _ := strings.Cut(line, " ")
		if _, err := fmt.Sscan(rest, &w, &i, &text); err != nil || w < 0 || w >= writers {
			t.Fatalf("damaged line %q: %v", line, err)
		}
		if text != strings.Repeat(string(rune('a'+w%26)), 50+w) || i != next[w] {
			t.Fatalf("damaged or misplaced line %q, want number %d", line, next[w])
		}
		next[w]++
	}
}
