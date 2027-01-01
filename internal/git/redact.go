package git

import (
	"regexp"
	"strings"
)

const redacted = "***"

// Go's regexp package matches in linear time, so none of these can backtrack
// catastrophically on hostile server output.
var (
	// urlUserinfo matches the credentials of a URL, from "://" up to the last @
	// that can belong to them. Group 1 is what precedes them.
	urlUserinfo = userinfoPatterns()

	// bareUserinfo matches user:secret@host without a scheme, which is how Git
	// reports the host of a git:// URL. The colon has to come before the first @,
	// which leaves scp-like user@host:path alone.
	bareUserinfo = regexp.MustCompile(`(^|[\s'"(<])[^\s/:@'"(<]+:[^\s/]+@`)

	// labelledSecret matches secrets that follow their name, kept in group 1 or 2.
	// The first alternative is URL parameters that commonly carry a token; a quote
	// ends the value unless the value evidently continues after it. The second is
	// the header that GIT_TRACE_CURL and GIT_CURL_VERBOSE print to stderr when
	// GIT_TRACE_REDACT=0 turns off Git's own redaction.
	labelledSecret = regexp.MustCompile(`(?i)([?&;](?:access_token|auth_token|oauth_token|private_token|job_token|token|api_key|password)=)(?:['"][a-z0-9%_-]|[^&;#\s'"<>])+|` +
		`(\b(?:proxy-)?authorization:[ \t]*(?:(?:basic|bearer|digest|negotiate|ntlm|token)[ \t]+)?)[^\s'"]*[^\s'"\]]`)
)

// userinfoPatterns returns the patterns for URLs directly after a single quote,
// after a double quote, and anywhere. Credentials end at whitespace, but those of
// a quoted URL, which is how Git prints most of them, may contain spaces up to
// the closing quote. A quoted pattern accepts both readings in turn, so that its
// result offers nothing to another pattern.
func userinfoPatterns() []*regexp.Regexp {
	var patterns []*regexp.Regexp
	for _, context := range []struct {
		before string
		chars  []string // negated character classes, without the closing bracket
	}{
		{`'[A-Za-z][A-Za-z0-9+.-]*://`, []string{`[^'\r\n`, `[^\s`}},
		{`"[A-Za-z][A-Za-z0-9+.-]*://`, []string{`[^"\r\n`, `[^\s`}},
		{`://`, []string{`[^\s`}},
	} {
		var inHost, badPort, inURL []string
		for _, c := range context.chars {
			inHost = append(inHost, c+`/]*@`)
			// What looks like the port is not a number of at most five digits.
			badPort = append(badPort, c+`/:\[]*:(?:`+c+`/]*`+c+`/\d]`+c+`/]*/|\d{6,}/|/`+c+`/])`)
			inURL = append(inURL, c+`]*@`)
		}
		patterns = append(patterns,
			regexp.MustCompile(`(`+context.before+`)(?:`+strings.Join(inHost, `|`)+`)+`),
			// The same for a secret with an unescaped slash. That makes the URL
			// malformed, which is why Git prints it unredacted. After a valid
			// port an @ further on belongs to the path.
			regexp.MustCompile(`(`+context.before+`)(?:`+strings.Join(badPort, `|`)+`)(?:`+strings.Join(inURL, `|`)+`)+`))
	}
	return patterns
}

// RedactCredentials replaces the secrets in text that Git or a remote wrote with
// "***" and keeps the rest readable, e.g. https://***@host/org/repo.git:
//
//   - everything before the host in a URL of any scheme, including a lone user
//     name, which may be a token (https://<token>@host);
//   - user:secret before @host without a scheme;
//   - the values of the URL parameters access_token, auth_token, oauth_token,
//     private_token, job_token, token, api_key and password;
//   - the value of Authorization and Proxy-Authorization headers.
//
// It leaves scp-like addresses alone (git@host:path, user@host:path): that syntax
// has no place for a password, and the login name helps to explain SSH failures.
// Two malformed URLs cannot be told from a harmless URL with an @ in its path and
// are not recognised: a lone token with an unescaped slash, and a password whose
// part before an unescaped slash looks like a port number.
//
// The function is idempotent. Apply it before truncating or splitting text, while
// URLs are in one piece.
func RedactCredentials(s string) string {
	// Userinfo is matched only between labelled secrets, and the delimiter after
	// such a secret is kept. Otherwise one replacement could remove what limits
	// another, and a second call would redact more than the first.
	var b strings.Builder
	rest := 0
	between := func(end int) {
		if rest > 0 && rest < end {
			b.WriteByte(s[rest]) // the delimiter, which is always ASCII
			rest++
		}
		b.WriteString(redactUserinfo(s[rest:end]))
	}
	for _, m := range labelledSecret.FindAllStringSubmatchIndex(s, -1) {
		between(m[0])
		b.WriteString(s[m[0]:max(m[3], m[5])]) // the name; the other group is -1
		b.WriteString(redacted)
		rest = m[1]
	}
	between(len(s))
	return b.String()
}

func redactUserinfo(s string) string {
	// The bare form comes first, because it may take a quote that would
	// otherwise end a URL.
	s = bareUserinfo.ReplaceAllString(s, "${1}"+redacted+"@")
	if strings.Contains(s, "://") {
		for _, pattern := range urlUserinfo {
			s = pattern.ReplaceAllString(s, "${1}"+redacted+"@")
		}
	}
	return s
}

// commandError is the failure of a child process. Its text, which includes what
// the process wrote to stderr, is redacted; cause remains available to errors.Is
// and errors.As and must not contain that output.
type commandError struct {
	text  string
	cause error
}

func newCommandError(detail string, cause error) error {
	return &commandError{text: RedactCredentials(detail + ": " + cause.Error()), cause: cause}
}

func (e *commandError) Error() string { return e.text }
func (e *commandError) Unwrap() error { return e.cause }
