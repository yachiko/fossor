package manageview

import (
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// These tests discard with real Git. They refer to nothing but keys and the
// repository, so they also run against older versions of the action.

// discardRepo is a repository whose first commit has the files sel.txt, exec.sh
// and dir/inner.txt, and with changes that no discard of another file may touch.
func discardRepo(t *testing.T) (m *Model, sh func(script string) string) {
	t.Helper()
	m, run := actionRepo(t, "staged.txt", "unstaged.txt", "both.txt")
	dir := m.Repo.Path
	sh = func(script string) string {
		t.Helper()
		cmd := exec.Command("sh", "-ec", script)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v: %s", script, err, out)
		}
		return string(out)
	}
	run("config", "core.fileMode", "true")
	sh(`seq 1 40 > sel.txt; seq 50 90 > exec.sh; mkdir dir; seq 100 140 > dir/inner.txt
		git add -A; git commit -qm files
		echo bystander > staged.txt; echo bystander > both.txt; git add staged.txt both.txt
		echo more >> both.txt; echo bystander > unstaged.txt
		echo bystander > sel.txt.orig; echo bystander > dir/untracked.txt`)
	return m, sh
}

// repoState maps every path of the working tree and of the index to its content.
func repoState(t *testing.T, root string) map[string]string {
	t.Helper()
	state := make(map[string]string)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() == ".git" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		content := info.Mode().String() + " "
		switch {
		case info.Mode().IsRegular():
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			content += string(data)
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			content += target
		}
		rel, err := filepath.Rel(root, path)
		state["file "+filepath.ToSlash(rel)] = content
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("git", "-C", root, "ls-files", "-z", "--stage").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00") {
		meta, path, _ := strings.Cut(entry, "\t")
		state["index "+path] += meta + ";" // a conflict has several
	}
	return state
}

func assertSameState(t *testing.T, got, want map[string]string) {
	t.Helper()
	for key := range want {
		if got[key] != want[key] {
			t.Errorf("%q = %q, want %q", key, got[key], want[key])
		}
	}
	for key := range got {
		if _, ok := want[key]; !ok {
			t.Errorf("%q appeared", key)
		}
	}
}

// assertAtHead checks that paths are in the index and in the working tree what
// they are in HEAD, and nothing where HEAD has nothing.
func assertAtHead(t *testing.T, root string, paths ...string) {
	t.Helper()
	gitOut := func(args ...string) (string, error) {
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).Output()
		return string(out), err
	}
	for _, path := range paths {
		status, err := gitOut("status", "--porcelain=v2", "-uall", "--", ":(literal)"+path)
		if err != nil || status != "" {
			t.Errorf("status of %q = %q, %v", path, status, err)
		}
		full := filepath.Join(root, path)
		want, err := gitOut("cat-file", "blob", "HEAD:"+path)
		info, statErr := os.Lstat(full)
		if err != nil {
			if !os.IsNotExist(statErr) {
				t.Errorf("%q, which HEAD lacks, still exists", path)
			}
			continue
		}
		if statErr != nil {
			t.Errorf("%q is missing: %v", path, statErr)
			continue
		}
		var got string
		if info.Mode()&fs.ModeSymlink != 0 {
			got, err = os.Readlink(full)
		} else {
			var data []byte
			data, err = os.ReadFile(full)
			got = string(data)
		}
		if err != nil || got != want {
			t.Errorf("%q = %q, %v; HEAD has %q", path, got, err, want)
		}
	}
}

// discardAndCheck discards the entry at path. The entry's paths must be at HEAD
// afterwards and everything else as before.
func discardAndCheck(t *testing.T, m *Model, path string, others ...string) {
	t.Helper()
	before := repoState(t, m.Repo.Path)
	selectChange(t, m, path)
	assertShown(t, press(t, m, "xy"), ": done")
	after := repoState(t, m.Repo.Path)

	paths := append([]string{path}, others...)
	assertAtHead(t, m.Repo.Path, paths...)
	for _, state := range []map[string]string{before, after} {
		maps.DeleteFunc(state, func(key, _ string) bool {
			_, name, _ := strings.Cut(key, " ")
			return slices.Contains(paths, name)
		})
	}
	assertSameState(t, after, before)
}

func TestDiscardResetsTheEntryToHead(t *testing.T) {
	for _, tc := range []struct {
		name, setup string
		status      string // what the setup is meant to produce
		paths       []string
	}{
		{"staged edit", `echo x > sel.txt; git add sel.txt`, "M ", []string{"sel.txt"}},
		{"unstaged edit", `echo x > sel.txt`, " M", []string{"sel.txt"}},
		{"staged and unstaged edits", `echo x > sel.txt; git add sel.txt; echo y > sel.txt`, "MM", []string{"sel.txt"}},
		{"staged edit, then deleted", `echo x > sel.txt; git add sel.txt; rm sel.txt`, "MD", []string{"sel.txt"}},
		{"staged deletion", `git rm -q sel.txt`, "D ", []string{"sel.txt"}},
		{"unstaged deletion", `rm sel.txt`, " D", []string{"sel.txt"}},
		{"staged deletion, intent to add", `git rm -q --cached sel.txt; echo x >> sel.txt; git add -N sel.txt`, "DA", []string{"sel.txt"}},
		{"staged new file", `echo x > new.txt; git add new.txt`, "A ", []string{"new.txt"}},
		{"staged new file, edited", `echo x > new.txt; git add new.txt; echo y > new.txt`, "AM", []string{"new.txt"}},
		{"staged new file, then deleted", `echo x > new.txt; git add new.txt; rm new.txt`, "AD", []string{"new.txt"}},
		{"intent to add", `echo x > new.txt; git add -N new.txt`, " A", []string{"new.txt"}},
		{"staged rename", `git mv sel.txt new.txt`, "R ", []string{"new.txt", "sel.txt"}},
		{"staged rename, staged edit", `git mv sel.txt new.txt; echo x >> new.txt; git add new.txt`, "R ", []string{"new.txt", "sel.txt"}},
		{"staged rename, unstaged edit", `git mv sel.txt new.txt; echo x >> new.txt`, "RM", []string{"new.txt", "sel.txt"}},
		{"staged rename, then deleted", `git mv sel.txt new.txt; rm new.txt`, "RD", []string{"new.txt", "sel.txt"}},
		{"staged rename across directories", `git mv dir/inner.txt new.txt`, "R ", []string{"new.txt", "dir/inner.txt"}},
		{"intent-to-add rename", `mv sel.txt new.txt; git add -N new.txt`, " R", []string{"new.txt", "sel.txt"}},
		// The source has changes of its own, listed as another entry, which stay.
		{"copy", `git config status.renames copies; cp sel.txt new.txt; echo x >> sel.txt; git add new.txt sel.txt`, "C ", []string{"new.txt"}},
		{"staged type change", `rm sel.txt; ln -s exec.sh sel.txt; git add sel.txt`, "T ", []string{"sel.txt"}},
		{"unstaged type change, link to a directory", `rm sel.txt; ln -s dir sel.txt`, " T", []string{"sel.txt"}},
		{"staged mode change", `chmod +x exec.sh; git add exec.sh`, "M ", []string{"exec.sh"}},
		{"unstaged mode change", `chmod +x exec.sh`, " M", []string{"exec.sh"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if runtime.GOOS == "windows" {
				t.Skip("needs symlinks and file modes")
			}
			m, sh := discardRepo(t)
			sh(tc.setup)
			selectChange(t, m, tc.paths[0])
			if c, _ := m.selectedChange(); string([]byte{c.Staged, c.Unstaged}) != tc.status {
				t.Fatalf("setup made %+v, want status %q", c, tc.status)
			}
			discardAndCheck(t, m, tc.paths[0], tc.paths[1:]...)
		})
	}
}

func TestDiscardWithUnusualNames(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("names are not valid there")
	}
	for _, name := range []string{"-rf", "s*[el].txt", ":(glob)*", "with space ", "zażółć 目录.txt", "line\nbreak", "di?/inner.txt"} {
		t.Run(name, func(t *testing.T) {
			m, _ := discardRepo(t)
			if err := os.MkdirAll(filepath.Join(m.Repo.Path, filepath.Dir(name)), 0o755); err != nil {
				t.Fatal(err)
			}
			// Git removes directories that become empty.
			writeFile(t, m.Repo.Path, filepath.Join(filepath.Dir(name), "keep"), "")
			git := func(args ...string) {
				t.Helper()
				if out, err := exec.Command("git", append([]string{"-C", m.Repo.Path}, args...)...).CombinedOutput(); err != nil {
					t.Fatalf("git %q: %v: %s", args, err, out)
				}
			}
			writeFile(t, m.Repo.Path, name, "new\n")
			git("add", "--", ":(literal)"+name)
			discardAndCheck(t, m, name)

			writeFile(t, m.Repo.Path, name, strings.Repeat("some content\n", 20))
			git("add", "--", ":(literal)"+name)
			git("commit", "-qm", "odd", "--", ":(literal)"+name)
			writeFile(t, m.Repo.Path, name, "edit\n")
			git("add", "--", ":(literal)"+name)
			discardAndCheck(t, m, name)

			git("mv", "--", name, name+"2")
			discardAndCheck(t, m, name+"2", name)
			git("mv", "--", name, "plain")
			discardAndCheck(t, m, "plain", name)
		})
	}
}

// Git's checkout would replace each of these blockers without a word.
func TestDiscardLosesNothingThatIsInTheWay(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs symlinks")
	}
	for _, tc := range []struct{ name, setup, path, message string }{
		{"untracked file at a staged deletion", `git rm -q sel.txt; echo mine > sel.txt`, "sel.txt", `would overwrite "sel.txt"`},
		{"untracked directory at a staged deletion", `git rm -q sel.txt; mkdir sel.txt; echo mine > sel.txt/f`, "sel.txt", `would overwrite "sel.txt`},
		{"untracked directory at an unstaged deletion", `rm sel.txt; mkdir sel.txt; echo mine > sel.txt/f`, "sel.txt", `would overwrite "sel.txt`},
		{"empty directory", `rm sel.txt; mkdir sel.txt`, "sel.txt", `would overwrite "sel.txt"`},
		{"ignored file", `git rm -q sel.txt; echo sel.txt > .git/info/exclude; echo mine > sel.txt`, "sel.txt", `would overwrite "sel.txt"`},
		{"untracked file at a rename's old path", `git mv sel.txt new.txt; echo mine > sel.txt`, "new.txt", `would overwrite "sel.txt"`},
		{"untracked directory at a rename's old path", `git mv sel.txt new.txt; mkdir sel.txt; echo mine > sel.txt/f`, "new.txt", `would overwrite "sel.txt`},
		{"untracked file at the parent", `git rm -q dir/inner.txt; rm -r dir; echo mine > dir`, "dir/inner.txt", `would overwrite "dir"`},
		{"link at the parent", `git rm -q dir/inner.txt; mv dir other; ln -s other dir`, "dir/inner.txt", `would overwrite "dir"`},
		{"staged file below the path, not on disk", `git rm -q sel.txt; mkdir sel.txt; echo mine > sel.txt/f; git add sel.txt/f; rm -r sel.txt`, "sel.txt", `would overwrite "sel.txt/f"`},
		{"new file is now a directory", `echo x > new.txt; git add new.txt; rm new.txt; mkdir new.txt; echo mine > new.txt/f`, "new.txt", `"new.txt" is a directory`},
		{"rename's new path is now a directory", `git mv sel.txt new.txt; rm new.txt; mkdir new.txt; echo mine > new.txt/f`, "new.txt", `"new.txt" is a directory`},
		{"link at the new file's parent", `mkdir a; echo mine > a/f; git add a/f; mv a b; ln -s b a`, "a/f", `"a" replaced the directory of "a/f"`},
		{"link at the rename's new parent", `mkdir a; git mv sel.txt a/f; mv a b; ln -s b a`, "a/f", `"a" replaced the directory of "a/f"`},
		{"nested repository added by accident", `git init -q nested; git -C nested -c user.name=t -c user.email=t@t commit -q --allow-empty -m x; git add nested 2>/dev/null; echo mine > nested/f`, "nested", `"nested" is a directory`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, sh := discardRepo(t)
			sh(tc.setup)
			selectTracked(t, m, tc.path)
			before := repoState(t, m.Repo.Path)
			assertShown(t, press(t, m, "xy"), tc.message, "nothing was done")
			assertSameState(t, repoState(t, m.Repo.Path), before)
		})
	}
}

// selectTracked selects the entry at path that is not the untracked one.
func selectTracked(t *testing.T, m *Model, path string) {
	t.Helper()
	selectChange(t, m, path)
	for i, c := range m.changes {
		if c.DestinationPath == path && c.Staged != '?' {
			m.fileCursor = i
		}
	}
}

func TestDiscardRefusesAConflict(t *testing.T) {
	m, sh := discardRepo(t)
	sh(`git stash -q; git switch -qc side; echo side > sel.txt; git rm -q exec.sh; git commit -qam side
		git switch -q main; echo main > sel.txt; echo main > exec.sh; git commit -qam main
		git merge side >/dev/null || true`)
	before := repoState(t, m.Repo.Path)
	for path, status := range map[string]string{"sel.txt": "UU", "exec.sh": "UD"} {
		selectChange(t, m, path)
		if c, _ := m.selectedChange(); string([]byte{c.Staged, c.Unstaged}) != status {
			t.Fatalf("setup made %+v, want %q", c, status)
		}
		if cmd := m.Update(runeKey('x')); cmd != nil || m.mode != modeNormal {
			t.Error("a conflict was offered for discarding")
		}
		assertShown(t, m.View(), "conflict: ")
	}
	assertSameState(t, repoState(t, m.Repo.Path), before)
}

func TestDiscardBeforeTheFirstCommit(t *testing.T) {
	m, sh := discardRepo(t)
	sh(`git checkout -q --orphan empty; git rm -rqf .; rm -rf dir sel.txt.orig
		echo x > a; echo x > edited; echo x > other; git add a edited other; echo y > edited
		echo x > intent; git add -N intent; echo x > untracked`)
	for _, path := range []string{"a", "edited", "intent"} {
		discardAndCheck(t, m, path)
	}
}

func TestDiscardNeverEntersASubmodule(t *testing.T) {
	m, sh := discardRepo(t)
	sh(`git stash -q; git init -q src; cd src; git config user.name t; git config user.email t@t
		echo one > f; git add f; git commit -qm one; cd ..
		git -c protocol.file.allow=always submodule add -q ./src sub; git commit -qm sub
		git config submodule.recurse true
		cd sub; git config user.name t; git config user.email t@t; echo two > f; git commit -qam two; cd ..
		git add sub; echo dirty > sub/f`)
	before, head := repoState(t, m.Repo.Path), sh(`git -C sub rev-parse HEAD`)
	selectChange(t, m, "sub")
	if cmd := m.Update(runeKey('x')); cmd != nil || m.mode != modeNormal {
		t.Error("a submodule was offered for discarding")
	}

	// Without its .gitmodules entry, it is listed like a file.
	sh(`git rm -q --cached .gitmodules; mv .gitmodules saved`)
	selectChange(t, m, "sub")
	assertShown(t, press(t, m, "xy"), `would overwrite "sub"`, "nothing was done")
	sh(`mv saved .gitmodules; git add .gitmodules`)
	assertSameState(t, repoState(t, m.Repo.Path), before)
	if got := sh(`git -C sub rev-parse HEAD`); got != head {
		t.Errorf("submodule HEAD moved from %s to %s", head, got)
	}

	// Discarding its staged deletion brings back the index entry, not the files.
	want := sh(`git ls-tree HEAD sub`)
	sh(`git reset -q; git rm -qf sub`)
	selectChange(t, m, "sub")
	assertShown(t, press(t, m, "xy"), "discard sub: done")
	if got := sh(`git diff --cached --name-only -- sub; git ls-tree HEAD sub; ls -A sub`); got != want {
		t.Errorf("after discarding the deletion: %q, want %q", got, want)
	}
}

func TestDiscardRefusesWhenTheEntryChangedMeanwhile(t *testing.T) {
	m, sh := discardRepo(t)
	sh(`echo x > sel.txt`)
	selectChange(t, m, "sel.txt")
	m.Update(runeKey('x')) // the prompt mentions no staged changes
	sh(`git add sel.txt; echo y > sel.txt`)
	before := repoState(t, m.Repo.Path)
	assertShown(t, press(t, m, "y"), "its state changed in the meantime; nothing was done")
	assertSameState(t, repoState(t, m.Repo.Path), before)
}
