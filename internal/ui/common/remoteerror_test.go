package common

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// gitError wraps stderr the way internal/git does.
func gitError(stderr string) error {
	return fmt.Errorf("%s: %w", strings.TrimSpace(stderr), errors.New("exit status 128"))
}

const sshAdvice = `fatal: Could not read from remote repository.

Please make sure you have the correct access rights
and the repository exists.
`

func TestRemoteErrorReason(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"HTTPS authentication failed", gitError(`remote: Support for password authentication was removed on August 13, 2021.
remote: Please see https://docs.example.org/auth for information on currently recommended modes of authentication.
fatal: Authentication failed for 'https://example.org/team/api.git/'`), "Authentication failed for 'https://example.org/team/api.git/'"},
		{"HTTPS without credentials", gitError("fatal: could not read Username for 'https://example.org': terminal prompts disabled"), "could not read Username for 'https://example.org': terminal prompts disabled"},
		{"SSH key rejected", gitError("git@example.org: Permission denied (publickey).\n" + sshAdvice), "git@example.org: Permission denied (publickey)."},
		{"SSH banner before the error", gitError("Warning: Permanently added 'example.org' (ED25519) to the list of known hosts.\n*** Authorised use only ***\ngit@example.org: Permission denied (publickey).\n" + sshAdvice), "git@example.org: Permission denied (publickey)."},
		{"SSH host key changed", gitError("@@@@@@@@@@@@@@\n@ WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED! @\n@@@@@@@@@@@@@@\nHost key verification failed.\n" + sshAdvice), "Host key verification failed."},
		{"HTTPS host unknown", gitError("fatal: unable to access 'https://example.org/team/api.git/': Could not resolve host: example.org"), "Could not resolve host: example.org"},
		{"SSH host unknown", gitError("ssh: Could not resolve hostname example.org: Name or service not known\n" + sshAdvice), "Could not resolve hostname example.org: Name or service not known"},
		{"HTTPS repository not found", gitError("remote: Repository not found.\nfatal: repository 'https://example.org/team/api.git/' not found"), "repository 'https://example.org/team/api.git/' not found"},
		{"SSH repository not found", gitError("ERROR: Repository not found.\n" + sshAdvice), "Repository not found."},
		{"SSH connection timed out", gitError("ssh: connect to host example.org port 22: Connection timed out\n" + sshAdvice), "connect to host example.org port 22: Connection timed out"},
		{"HTTP status is no label", gitError("fatal: unable to access 'https://example.org/api.git/': The requested URL returned error: 403"), "The requested URL returned error: 403"},
		{"remote banner with the error inside", gitError("remote: \nremote: =====\nremote: Welcome to the code server\nremote: \nremote: ERROR: The project could not be found.\nremote: \nremote: =====\n" + sshAdvice), "The project could not be found."},
		{"remote banner before the error", gitError("remote: Welcome to the code server\nremote: Maintenance on Sunday\nfatal: protocol error: bad pack header"), "protocol error: bad pack header"},
		{"remote text is all there is", gitError("remote: Your account is suspended.\n" + sshAdvice), "Your account is suspended."},
		{"only boilerplate", gitError(sshAdvice), "Could not read from remote repository."},
		{"first of several errors", gitError("error: RPC failed; curl 56 Recv failure: Connection reset by peer\nfatal: early EOF"), "RPC failed; curl 56 Recv failure: Connection reset by peer"},
		{"pull over local changes", gitError("From example.org:team/api\n   abc1234..def5678  main       -> origin/main\nerror: Your local changes to the following files would be overwritten by merge:\n\tmain.go\nPlease commit your changes or stash them before you merge.\nAborting"), "Your local changes to the following files would be overwritten by merge"},
		{"pull without upstream strategy", gitError("hint: You have divergent branches.\nhint: git config pull.rebase false\nfatal: Need to specify how to reconcile divergent branches."), "Need to specify how to reconcile divergent branches."},
		{"rejected ref", gitError("From example.org:team/api\n ! [rejected]        v1.0       -> v1.0  (would clobber existing tag)"), "! [rejected] v1.0 -> v1.0 (would clobber existing tag)"},
		{"progress explains nothing", gitError("From example.org:team/api\n   abc1234..def5678  main       -> origin/main"), unexplainedRemoteError},
		{"own timeout", fmt.Errorf("git fetch timed out: %w", context.DeadlineExceeded), "git fetch timed out"},
		{"own timeout with remote", errors.New("fetch from origin timed out after 30s"), "fetch from origin timed out after 30s"},
		{"skipped host", errors.New("host example.org did not respond, fetch skipped (press f to retry)"), "host example.org did not respond, fetch skipped (press f to retry)"},
		{"bare deadline", context.DeadlineExceeded, "timed out"},
		{"wrapped git message", fmt.Errorf("get status: %w", gitError("fatal: not a git repository")), "not a git repository"},
		{"exit status in front", errors.New("exit status 128: fatal: early EOF"), "early EOF"},
		{"fetch and status failed", errors.Join(errors.New("fetch from origin timed out after 30s"), gitError("fatal: not a git repository")), "fetch from origin timed out after 30s"},
		{"no error", nil, unexplainedRemoteError},
		{"empty text", errors.New(""), unexplainedRemoteError},
		{"blank text", errors.New(" \n\t\n"), unexplainedRemoteError},
		{"empty stderr", gitError(""), unexplainedRemoteError},
		{"killed", errors.New(": signal: killed"), unexplainedRemoteError},
		{"token in URL", gitError("fatal: Authentication failed for 'https://user:s3cret@example.org/api.git/'"), "Authentication failed for 'https://***@example.org/api.git/'"},
		{"token only, with @", gitError("fatal: repository 'https://s3@cret@example.org:8443/api.git/' not found"), "repository 'https://***@example.org:8443/api.git/' not found"},
		{"several URLs", errors.New("https://s3cret@a.example redirected to ssh://git:s3cret@b.example/x"), "https://***@a.example redirected to ssh://***@b.example/x"},
		{"@ in URL path", errors.New("cannot read https://example.org/scope/@pkg"), "cannot read https://example.org/scope/@pkg"},
		{"control characters", errors.New("fatal: evil\x1b[2J\u009b\thost\x07"), "evil?[2J? host?"},
		{"carriage returns", errors.New("Connecting\rfatal: offline\r\n"), "offline"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := RemoteErrorReason(tc.err)
			if got != tc.want {
				t.Errorf("reason = %q, want %q", got, tc.want)
			}
			if strings.Contains(got, "cret") {
				t.Errorf("reason %q shows a credential", got)
			}
		})
	}
}

func TestRemoteErrorReasonIsBounded(t *testing.T) {
	got := RemoteErrorReason(errors.New("fatal: " + strings.Repeat("long ", 10000)))
	if ansi.StringWidth(got) != maxReasonWidth || !strings.HasSuffix(got, "…") {
		t.Errorf("reason is %d cells wide, want %d ending in an ellipsis", ansi.StringWidth(got), maxReasonWidth)
	}
}
