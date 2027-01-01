package git

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// maxDebugLogSize is the size beyond which StartDebugLog rotates the log.
	maxDebugLogSize = 5 << 20
	// debugLogBuffer is how many bytes of complete lines are held back.
	debugLogBuffer = 32 << 10
	// debugLogGrace is how long stopping waits for a cancelled scan to write its
	// summary, which matters most when the user quit because the scan took too long.
	debugLogGrace = 2 * time.Second
)

// activeDebugLog is nil unless debugging is enabled, which is decided once, by
// StartDebugLog. Checking it is the only cost of diagnostics otherwise.
var activeDebugLog atomic.Pointer[debugFile]

// debugFile is the open debug log. It is safe for concurrent use and only ever
// writes complete lines to the file. Diagnostics are best effort, so write
// errors are ignored.
type debugFile struct {
	mu   sync.Mutex
	file *os.File // nil once closed
	buf  []byte

	scans atomic.Int64 // scans whose record is incomplete
}

// StartDebugLog enables the debug log at ~/.cache/fossor/debug.log if
// FOSSOR_DEBUG is 1. The caller must call stop before the program ends. An
// unwritable log leaves debugging off.
func StartDebugLog() (stop func()) {
	if os.Getenv("FOSSOR_DEBUG") != "1" {
		return func() {}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return func() {}
	}
	log, err := openDebugFile(filepath.Join(home, ".cache", "fossor", "debug.log"))
	if err != nil {
		return func() {}
	}
	activeDebugLog.Store(log)
	return func() {
		for deadline := time.Now().Add(debugLogGrace); log.scans.Load() > 0 && time.Now().Before(deadline); {
			time.Sleep(time.Millisecond)
		}
		activeDebugLog.CompareAndSwap(log, nil)
		log.close()
	}
}

// openDebugFile opens path for appending, after moving a large one out of the
// way. The log contains paths, so only its owner may read it.
func openDebugFile(path string) (*debugFile, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	if info, err := os.Stat(path); err == nil {
		// Earlier versions created the file readable by everyone.
		_ = os.Chmod(path, 0600)
		if info.Size() > maxDebugLogSize {
			_ = os.Rename(path, path+".1")
		}
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	return &debugFile{file: file}, nil
}

// write appends one line, without its newline, after the current time.
func (l *debugFile) write(line []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return
	}
	l.buf = time.Now().AppendFormat(l.buf, time.RFC3339)
	l.buf = append(l.buf, ' ')
	l.buf = append(l.buf, line...)
	l.buf = append(l.buf, '\n')
	if len(l.buf) >= debugLogBuffer {
		l.flushLocked()
	}
}

func (l *debugFile) flush() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.flushLocked()
}

func (l *debugFile) flushLocked() {
	if l.file != nil && len(l.buf) > 0 {
		_, _ = l.file.Write(l.buf)
		l.buf = l.buf[:0]
	}
}

func (l *debugFile) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.flushLocked()
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
	}
}

// debugLog writes a message about a rare event to the debug log, if enabled. It
// appears in the file at once.
func debugLog(format string, args ...any) {
	log := activeDebugLog.Load()
	if log == nil {
		return
	}
	log.write([]byte(Sanitize(fmt.Sprintf(format, args...))))
	log.flush()
}
