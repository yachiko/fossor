package git

import (
	"context"
	"errors"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRedactCredentials(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"user and secret", "https://user:SECRET@host/org/repo.git", "https://***@host/org/repo.git"},
		{"lone token", "https://SECRET@host/org/repo.git", "https://***@host/org/repo.git"},
		{"empty user", "https://:SECRET@host/r", "https://***@host/r"},
		{"empty secret", "https://SECRET:@host/r", "https://***@host/r"},
		{"no path", "https://user:SECRET@host", "https://***@host"},
		{"port", "https://user:SECRET@host:8443/r", "https://***@host:8443/r"},
		{"IPv6", "https://user:SECRET@[2001:db8::1]:8443/r", "https://***@[2001:db8::1]:8443/r"},
		{"other scheme", "ssh://git:SECRET@host/r", "ssh://***@host/r"},
		{"remote helper", "git-remote-https::https://SECRET@host/r", "git-remote-https::https://***@host/r"},
		{"percent-encoded", "https://user:SECRET%40%2F%3a@host/r", "https://***@host/r"},
		{"unusual characters", `https://us.er:SECRET!$&'()*+,;="<>[]{}|\^~:é` + "\x1b\xff@host/r", "https://***@host/r"},
		{"at signs in secret", "https://user:SECRET@SECRET@host/r", "https://***@host/r"},
		{"query and fragment characters in secret", "https://user:SECRET?SECRET#SECRET@host/r", "https://***@host/r"},
		{"slash in secret", "fatal: unable to access 'https://user:SEC/SECRET@host/r/': URL rejected", "fatal: unable to access 'https://***@host/r/': URL rejected"},
		{"several slashes in secret", "https://user:SEC/SECRET//SECRET@SECRET@host/r", "https://***@host/r"},
		{"leading slash in secret", "https://user:/SECRET@host/r", "https://***@host/r"},
		{"long number before slash in secret", "https://user:123456/SECRET@host/r", "https://***@host/r"},
		{"at sign and slash in secret", "https://user:SECRET@SEC:SECRET/SECRET@host/r", "https://***@host/r"},
		{"space in quoted secret", "'https://user:SECRET SECRET@host/r' not found", "'https://***@host/r' not found"},
		{"space and slash in quoted secret", `"https://user:SEC RET/SECRET@host/r" not found`, `"https://***@host/r" not found`},
		{"several URLs", "https://SECRET@a/x redirected to http://u:SECRET@b/y, then https://c/z", "https://***@a/x redirected to http://***@b/y, then https://c/z"},
		{"adjacent URLs", "https://u:SECRET@a/x,https://u:SECRET@b/y", "https://***@a/x,https://***@b/y"},
		{"several lines", "remote: https://SECRET@a/x\nfatal: 'https://SECRET@b/y'\n", "remote: https://***@a/x\nfatal: 'https://***@b/y'\n"},
		{"punctuation", "(see https://user:SECRET@host).", "(see https://***@host)."},
		{"markup", "<https://user:SECRET@host/r>", "<https://***@host/r>"},
		{"no scheme", "fatal: unable to look up user:SECRET@host (port 9418)", "fatal: unable to look up ***@host (port 9418)"},
		{"no scheme, at sign in secret", "user:SECRET@SECRET@host:path", "***@host:path"},

		{"parameter", "'https://host/r?private_token=SECRET/': refused", "'https://host/r?private_token=***': refused"},
		{"several parameters", "https://host/r?a=1&access_token=SECRET&b=2;Token=SECRET#top", "https://host/r?a=1&access_token=***&b=2;Token=***#top"},
		{"all parameters", "?auth_token=SECRET&oauth_token=SECRET&job_token=SECRET&api_key=SECRET&password=SECRET", "?auth_token=***&oauth_token=***&job_token=***&api_key=***&password=***"},
		{"quote in parameter", "'https://host/r?token=SEC'SECRET'", "'https://host/r?token=***'"},
		{"userinfo and parameter", "https://u:SECRET@host/r?token=SECRET", "https://***@host/r?token=***"},

		{"basic header", "=> Send header: Authorization: Basic SECRET==", "=> Send header: Authorization: Basic ***"},
		{"bearer header", "[authorization: bearer SECRET]", "[authorization: bearer ***]"},
		{"proxy header", "Proxy-Authorization:\tBasic SECRET\nnext", "Proxy-Authorization:\tBasic ***\nnext"},
		{"header without type", "'http.extraHeader=Authorization: SECRET' fetch", "'http.extraHeader=Authorization: ***' fetch"},

		{"scp-like", "git@host:org/repo.git: Permission denied", "git@host:org/repo.git: Permission denied"},
		{"scp-like with other user", "deploy@host:org/repo@v2.git", "deploy@host:org/repo@v2.git"},
		{"at sign in path", "https://host/scope/@pkg", "https://host/scope/@pkg"},
		{"at sign in path after port", "https://host:8443/scope/@pkg", "https://host:8443/scope/@pkg"},
		{"at sign in path after IPv6", "https://[2001:db8::1]/scope/@pkg", "https://[2001:db8::1]/scope/@pkg"},
		{"mail address after URL", "'https://host': ask admin@host", "'https://host': ask admin@host"},
		{"mail address after colon", "see https://host: admin@host", "see https://host: admin@host"},
		{"local path", "'/srv/a:b@c/repo' does not appear to be a git repository", "'/srv/a:b@c/repo' does not appear to be a git repository"},
		{"branch", "feature/token=x@{u}", "feature/token=x@{u}"},
		{"other parameters", "https://host/r?service=git-upload-pack&my_token_count=3", "https://host/r?service=git-upload-pack&my_token_count=3"},
		{"authentication challenge", `WWW-Authenticate: Basic realm="x"`, `WWW-Authenticate: Basic realm="x"`},
		{"plain text", "fatal: early EOF", "fatal: early EOF"},
		{"empty", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := RedactCredentials(tc.in)
			if got != tc.want {
				t.Errorf("RedactCredentials(%q)\n got %q\nwant %q", tc.in, got, tc.want)
			}
			if again := RedactCredentials(got); again != got {
				t.Errorf("not idempotent: %q became %q", got, again)
			}
		})
	}
}

// Random strings built from the characters and words the patterns care about.
func TestRedactCredentialsIsIdempotent(t *testing.T) {
	parts := []string{"https", "://", "/", ":", "@", "'", `"`, " ", "\n", "\t", "?", "&", "#", "[", "]", "<", "=", ";", "(", "1", "123456", "a", "***",
		"token", "?token=", "Authorization:", "Basic", "Bearer ", "é", "\xff"}
	rng := rand.New(rand.NewSource(1))
	for range 20000 {
		var b strings.Builder
		for range rng.Intn(16) {
			b.WriteString(parts[rng.Intn(len(parts))])
		}
		once := RedactCredentials(b.String())
		if twice := RedactCredentials(once); twice != once {
			t.Fatalf("%q became %q, then %q", b.String(), once, twice)
		}
	}
}

// Quadratic matching would take about a minute for these inputs.
func TestRedactCredentialsIsLinear(t *testing.T) {
	const size = 32 << 10
	for _, unit := range []string{
		"a", "@", ":", "/", "'", "://", "a://", "a://b:c/", "'a://b:c/", "'a://b c", `"a://b:`, "a://@", "a://b:c/@", "a:b", " a:b", "a:b@",
		"?token=", "?token='a", "Authorization:", "Authorization: Basic ", "https://u:p/",
	} {
		for _, tail := range []string{"", "@"} {
			in := strings.Repeat(unit, size/len(unit)) + tail
			start := time.Now()
			RedactCredentials(in)
			if elapsed := time.Since(start); elapsed > 5*time.Second {
				t.Errorf("%q repeated, ending in %q: took %v", unit, tail, elapsed)
			}
		}
	}
}

func TestCommandErrorsAreRedactedAndInspectable(t *testing.T) {
	dir := setupTestRepo(t)
	g := NewExecGit()
	ctx := context.Background()
	assertRedacted := func(t *testing.T, err error) {
		t.Helper()
		for e := err; e != nil; e = errors.Unwrap(e) {
			if strings.Contains(e.Error(), "MARKER") {
				t.Errorf("error shows a credential: %v", e)
			}
		}
	}

	t.Run("exit code", func(t *testing.T) {
		// The URL takes the place of a remote name; git repeats it.
		_, err := g.RunCommand(ctx, dir, "fetch", "http://user:MARK/MARKER@127.0.0.1:1/r?token=MARKER")
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 128 {
			t.Fatalf("err = %v, want exit code 128", err)
		}
		if !strings.Contains(err.Error(), "http://***@127.0.0.1:1/r?token=***") {
			t.Errorf("err = %v, want the redacted URL", err)
		}
		assertRedacted(t, err)
	})
	t.Run("raw output", func(t *testing.T) {
		_, err := g.runRaw(ctx, dir, "rev-parse", "--verify", "https://user:MARKER@host/r")
		if err == nil {
			t.Fatal("want an error")
		}
		assertRedacted(t, err)
	})
	t.Run("deadline", func(t *testing.T) {
		ctx, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
		defer cancel()
		err := g.Fetch(ctx, dir)
		if !errors.Is(err, context.DeadlineExceeded) || !strings.HasPrefix(err.Error(), "git fetch timed out") {
			t.Errorf("err = %v, want a timeout", err)
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(ctx)
		cancel()
		if err := g.Fetch(ctx, dir); !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v, want it to be context.Canceled", err)
		}
	})
	t.Run("sentinel", func(t *testing.T) {
		_, err := g.GetRepoInfo(ctx, t.TempDir())
		var exit *exec.ExitError
		if !errors.Is(err, ErrNotWorktree) || !errors.As(err, &exit) {
			t.Errorf("err = %v, want ErrNotWorktree with the exit error", err)
		}
	})
	t.Run("other program", func(t *testing.T) {
		_, err := g.RunShellCommand(ctx, dir, "git", "fetch", "http://user:MARK/MARKER@127.0.0.1:1/r")
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			t.Errorf("err = %v, want an exit error", err)
		}
		assertRedacted(t, err)
		if _, err := g.RunShellCommand(ctx, dir, "no-such-program"); !errors.Is(err, exec.ErrNotFound) {
			t.Errorf("err = %v, want exec.ErrNotFound", err)
		}
	})
}

func TestFilesOnDiskAreRedacted(t *testing.T) {
	home, old := t.TempDir(), CacheDir
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("FOSSOR_DEBUG", "1")
	CacheDir = t.TempDir()
	t.Cleanup(func() { CacheDir = old })

	debugLog("failed repo=%s err=%v", "/srv/a@b", errors.New("https://user:MARKER@host/r"))
	SaveDiscoveryCache("/srv", false, NextDiscoveryCacheSeq(), []RepoInfo{{
		Path: "/srv/a@b", Remote: "https://user:MARKER@host/r", Error: errors.New("https://user:MARKER@host/r"),
	}})
	for _, path := range []string{filepath.Join(home, ".cache", "fossor", "debug.log"), filepath.Join(CacheDir, "repositories.json")} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := string(data); strings.Contains(got, "MARKER") || !strings.Contains(got, "https://***@host/r") || !strings.Contains(got, "/srv/a@b") {
			t.Errorf("%s = %q, want redacted URLs and the unchanged path", filepath.Base(path), got)
		}
	}
}
