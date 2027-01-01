package common

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"

	"github.com/yachiko/fossor/internal/git"
)

// unexplainedRemoteError stands in for a failure that came without a usable text.
const unexplainedRemoteError = "remote operation failed (no reason given)"

// maxReasonWidth bounds a reason; no status bar is expected to be wider.
const maxReasonWidth = 400

var (
	// urlUserinfo matches the credentials of a URL up to the last @ before its path.
	urlUserinfo = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)[^\s/]*@`)
	// processStatus is what wrapping an exec or context error appends to git's stderr.
	processStatus = regexp.MustCompile(`(?:(?:^|:)\s*(?:exit status \d+|signal: [a-z ]+|context deadline exceeded))+$`)
	// messageLabel is a prefix naming the source or severity of a line.
	messageLabel = regexp.MustCompile(`(?i)^(?:(fatal|error)|(remote)|(warning|hint)|ssh|exit status \d+):(?:\s+|$)`)
	// unableToAccess precedes the explanation in git's HTTP errors.
	unableToAccess = regexp.MustCompile(`^unable to access '[^']*': `)
)

// uninformative lists phrases, in lower case, of lines that only say that
// something failed or advise what to do about it.
var uninformative = []string{
	"could not read from remote repository",
	"please make sure you have the correct access rights",
	"and the repository exists.",
	"the remote end hung up unexpectedly",
	"could not fetch ",
	"aborting",
}

// lineRank orders the lines of an error by how well they explain it.
type lineRank int

const (
	rankNone    lineRank = iota
	rankVague            // uninformative, a warning or a hint
	rankRemote           // other output of the server, often a banner
	rankPlain            // no severity: messages of ssh and of fossor itself
	rankFailure          // marked as an error
)

// RemoteErrorReason reduces the error of a fetch or pull to the one line that
// explains it best, without labels such as "fatal:" and safe for display:
// credentials in URLs are redacted and control characters neutralised. The
// result is never empty.
func RemoteErrorReason(err error) string {
	if err == nil {
		return unexplainedRemoteError
	}
	// Of joined errors, the first one is the failed remote operation.
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		if parts := joined.Unwrap(); len(parts) > 0 && err.Error() == errors.Join(parts...).Error() {
			return RemoteErrorReason(parts[0])
		}
	}

	// Redact first, while URLs are still in one piece.
	text := urlUserinfo.ReplaceAllString(err.Error(), "${1}***@")
	text = processStatus.ReplaceAllString(strings.TrimSpace(text), "")
	best, bestRank := "", rankNone
	for _, line := range strings.FieldsFunc(text, func(r rune) bool { return r == '\n' || r == '\r' }) {
		line, rank := rankLine(line)
		// ssh explains itself last, after banners; everything else first.
		if rank > bestRank || rank == rankPlain && rank == bestRank {
			best, bestRank = line, rank
		}
	}
	switch {
	case best != "":
		return ansi.Truncate(best, maxReasonWidth, "…")
	case errors.Is(err, context.DeadlineExceeded):
		return "timed out"
	}
	return unexplainedRemoteError
}

// rankLine cleans one line of an error and ranks it. Blank lines, rulers and
// git's progress output get rankNone.
func rankLine(line string) (string, lineRank) {
	line = strings.Join(strings.Fields(git.Sanitize(line)), " ")
	rank := rankPlain
	// Wrapping may have put context in front of git's own message.
	if _, message, found := strings.Cut(line, "fatal: "); found {
		line, rank = message, rankFailure
	}
	for {
		label := messageLabel.FindStringSubmatch(line)
		if label == nil {
			break
		}
		line = line[len(label[0]):]
		switch {
		case label[1] != "":
			rank = rankFailure
		case label[2] != "" && rank == rankPlain:
			rank = rankRemote
		case label[3] != "":
			rank = rankVague
		}
	}
	line = strings.TrimRight(unableToAccess.ReplaceAllString(line, ""), " :")

	if !strings.ContainsFunc(line, unicode.IsLetter) {
		return "", rankNone
	}
	if rank == rankPlain && isFetchProgress(line) {
		return "", rankNone
	}
	lower := strings.ToLower(line)
	for _, phrase := range uninformative {
		if strings.HasPrefix(lower, phrase) {
			return line, rankVague
		}
	}
	return line, rank
}

// isFetchProgress recognises the ref summary that git writes to stderr even if
// the operation fails later. Rejected refs, marked with "!", are no progress.
func isFetchProgress(line string) bool {
	return strings.HasPrefix(line, "From ") || strings.HasPrefix(line, "Fetching ") ||
		strings.Contains(line, " -> ") && !strings.HasPrefix(line, "!")
}
