package manageview

import (
	"runtime"
	"strings"
	"testing"
)

// gitlinkRepo has nested repositories that no .gitmodules mentions, in every
// state the Status tab can show them in, plus one in a directory with a space.
func gitlinkRepo(t *testing.T) (m *Model, sh func(script string) string) {
	t.Helper()
	m, sh = discardRepo(t)
	sh(`git stash -q; git clean -qfd
		for r in modified dirty missing "with space" staged intent untracked; do
			git init -q "$r"; cd "$r"; git config user.name t; git config user.email t@t
			echo "$r" > file; git add file; git commit -qm one; cd ..
		done
		git add modified dirty missing "with space" 2>/dev/null; git commit -qm links
		for r in modified "with space"; do git -C "$r" commit -q --allow-empty -m two; done
		echo mine >> dirty/file; rm -rf missing
		git add staged 2>/dev/null; git add -N intent 2>/dev/null`)
	return m, sh
}

var gitlinks = []struct{ path, status, diff string }{
	{"modified", " M", "> two"},
	{"dirty", " M", "dirty"},
	{"missing", " D", "submodule deleted"},
	{"with space", " M", "> two"},
	{"staged", "A ", "new submodule"},
	{"intent", " A", "new submodule"},
	{"untracked/", "??", ""},
}

// Discarding or deleting would have to touch a whole repository.
func TestGitlinksAreTreatedLikeSubmodules(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs sh")
	}
	m, sh := gitlinkRepo(t)
	before := repoState(t, m.Repo.Path)
	for _, tc := range gitlinks {
		t.Run(tc.path, func(t *testing.T) {
			selectChange(t, m, tc.path)
			change, _ := m.selectedChange()
			if got := string([]byte{change.Staged, change.Unstaged}); got != tc.status || !change.IsSubmodule {
				t.Errorf("status = %q, submodule = %v; want %q", got, change.IsSubmodule, tc.status)
			}
			m.HandleInternalMsg(m.loadDiff(change)())
			if m.diffErr != nil || !m.diffLoaded {
				t.Errorf("diff: %v", m.diffErr)
			}
			assertShown(t, m.View(), "[sub]", tc.diff)

			for _, key := range "xX" {
				if cmd := m.Update(runeKey(key)); cmd != nil || m.mode != modeNormal {
					t.Errorf("%c was offered", key)
					m.closeConfirm()
				}
			}
			assertSameState(t, repoState(t, m.Repo.Path), before)
		})
	}

	files := func() string { return sh(`cat staged/file intent/file untracked/file modified/file dirty/file`) }
	content := files()
	for path, staged := range map[string]string{"modified": "M ", "untracked/": "A ", "intent": "A ", "missing": "D "} {
		selectChange(t, m, path)
		press(t, m, "i")
		path = strings.TrimSuffix(path, "/")
		if got := sh("git status --porcelain -- " + path); !strings.HasPrefix(got, staged) {
			t.Errorf("%s after stage: %q, want %q", path, got, staged)
		}
		selectChange(t, m, path)
		press(t, m, "I")
		if got := sh("git diff --cached --name-only -- " + path); got != "" {
			t.Errorf("%s is still staged", path)
		}
	}
	if got := files(); got != content {
		t.Error("staging and unstaging changed files of a nested repository")
	}
}
