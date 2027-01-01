package git

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// remoteHost returns the lower-case host that Git contacts for url, without port
// or credentials. It is empty for a local path and for anything unrecognized.
func remoteHost(url string) string {
	if helper, address, ok := strings.Cut(url, "::"); ok && isSchemeName(helper) {
		url = address // <helper>::<address>, for example codecommit::https://host/repo
		if !strings.Contains(url, "://") {
			return ""
		}
	}
	scheme, rest, hasScheme := strings.Cut(url, "://")
	if hasScheme {
		if strings.EqualFold(scheme, "file") {
			return ""
		}
		if i := strings.IndexAny(rest, "/?#"); i >= 0 {
			rest = rest[:i]
		}
	} else {
		// The scp-like form needs a colon before the first slash.
		rest, _, _ = strings.Cut(url, "/")
		if !strings.Contains(rest, ":") {
			return ""
		}
	}
	rest = rest[strings.LastIndex(rest, "@")+1:]

	var host string
	if bracketed, ok := strings.CutPrefix(rest, "["); ok {
		host, _, _ = strings.Cut(bracketed, "]")
		// The scp-like form also allows [host:port]:path and [user@host:port]:path.
		if strings.Count(host, ":") == 1 {
			host, _, _ = strings.Cut(host, ":")
		}
	} else {
		host, _, _ = strings.Cut(rest, ":")
	}
	if !hasScheme && len(host) == 1 {
		return "" // a Windows drive, as in C:\repo
	}
	return strings.ToLower(host)
}

func isSchemeName(s string) bool {
	for _, c := range s {
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && !strings.ContainsRune("+-.", c) {
			return false
		}
	}
	return s != ""
}

// unresponsiveAfter is how many timeouts without a success in between make a
// scan stop contacting a host.
const unresponsiveAfter = 2

// hostHealth tracks which hosts stopped answering during one scan. The empty
// host stands for local remotes, which are never unresponsive. It is safe for
// concurrent use.
type hostHealth struct {
	mu       sync.Mutex
	timeouts map[string]int // since the host's last success
}

func newHostHealth() *hostHealth {
	return &hostHealth{timeouts: make(map[string]int)}
}

func (h *hostHealth) unresponsive(host string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.timeouts[host] >= unresponsiveAfter
}

// observe records the result of a remote call to host. Failures other than
// timeouts are ignored: they come quickly, so they do not hold up a scan.
func (h *hostHealth) observe(host string, err error) {
	if host == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if err == nil || errors.Is(err, ErrNoRemoteHEAD) {
		delete(h.timeouts, host)
	} else if isRemoteTimeout(err) {
		h.timeouts[host]++
	}
}

// timeoutMessages report timeouts that Git's transports detect themselves, which
// can happen before Fossor's own limit: a stalled HTTP transfer (stallOptions), or
// a connection attempt given up by the system or by SSH's ConnectTimeout.
var timeoutMessages = []string{
	"Operation too slow",
	"Connection timed out",
	"Operation timed out",
}

func isRemoteTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	message := err.Error()
	for _, m := range timeoutMessages {
		if strings.Contains(message, m) {
			return true
		}
	}
	return false
}

// unresponsiveHostError reports a fetch that was not attempted.
type unresponsiveHostError struct {
	host string
}

func (e *unresponsiveHostError) Error() string {
	return fmt.Sprintf("host %s did not respond, fetch skipped (press f to retry)", Sanitize(e.host))
}
