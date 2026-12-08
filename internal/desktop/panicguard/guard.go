// Package panicguard contains only explicitly wrapped desktop event callbacks.
// It neither installs process-wide recovery nor changes fatal runtime invariants.
package panicguard

import (
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"
)

const (
	MaxLogBytes  = 5 * 1024 * 1024
	RepeatWindow = 60 * time.Second
	maxDistinct  = 64
	maxSites     = 256
)

type suppressed struct {
	repeats  uint64
	distinct int
}
type site struct {
	last     time.Time
	repeats  uint64
	distinct map[uint64]struct{}
}
type repeatFilter struct{ seen map[string]*site }

func (f *repeatFilter) admit(at, message string, now time.Time) *suppressed {
	if f.seen == nil {
		f.seen = map[string]*site{}
	}
	if old := f.seen[at]; old != nil {
		if now.Sub(old.last) < RepeatWindow {
			old.repeats++
			if len(old.distinct) < maxDistinct {
				h := fnv.New64a()
				_, _ = h.Write([]byte(message))
				old.distinct[h.Sum64()] = struct{}{}
			}
			return nil
		}
		out := &suppressed{old.repeats, len(old.distinct)}
		old.last = now
		old.repeats = 0
		clear(old.distinct)
		return out
	}
	if len(f.seen) >= maxSites {
		clear(f.seen)
	}
	f.seen[at] = &site{last: now, distinct: map[uint64]struct{}{}}
	return &suppressed{}
}

type Options struct {
	// Path is captured by the native host. Empty disables filesystem effects;
	// unit tests never discover HOME or another application's log implicitly.
	Path      string
	Version   string
	Now       func() time.Time
	Backtrace func() []byte
	Stderr    io.Writer
}
type Logger struct {
	path, version string
	now           func() time.Time
	backtrace     func() []byte
	stderr        io.Writer
	filterMu      sync.Mutex
	filter        repeatFilter
	writeMu       sync.Mutex
}

func New(o Options) *Logger {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Backtrace == nil {
		o.Backtrace = debug.Stack
	}
	if o.Stderr == nil {
		o.Stderr = os.Stderr
	}
	if o.Version == "" {
		o.Version = "unknown"
	}
	return &Logger{path: o.Path, version: o.Version, now: o.Now, backtrace: o.Backtrace, stderr: o.Stderr}
}
func (l *Logger) admit(at, message string) *suppressed {
	l.filterMu.Lock()
	defer l.filterMu.Unlock()
	return l.filter.admit(at, message, l.now())
}

// rotate retains one complete previous generation, including its oldest entry.
// Source cap semantics are strictly greater-than, not greater-or-equal.
func rotate(path string, cap int64) (int64, bool) {
	st, e := os.Stat(path)
	if e != nil || st.Size() <= cap {
		return 0, false
	}
	if os.Rename(path, path+".1") != nil {
		return 0, false
	}
	return st.Size(), true
}
func (l *Logger) appendLocked(line string) {
	if l.path == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(l.path), 0700)
	was, rotated := rotate(l.path, MaxLogBytes)
	f, e := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		return
	}
	defer f.Close()
	if rotated {
		_, _ = fmt.Fprintf(f, "=== log rotated to desktop-panic.log.1 (was %d bytes)\n\n", was)
	}
	_, _ = io.WriteString(f, line)
}

// Append is also the source Objective-C exception sink. It is best effort and
// serialized with panic logging so rotation cannot lose an admitted entry.
func (l *Logger) Append(line string) {
	if l == nil {
		return
	}
	l.writeMu.Lock()
	defer l.writeMu.Unlock()
	l.appendLocked(line)
}

var implementationFile = func() string { _, file, _, _ := runtime.Caller(0); return file }()

func panicSite() string {
	pcs := make([]uintptr, 32)
	n := runtime.Callers(2, pcs)
	frames := runtime.CallersFrames(pcs[:n])
	for {
		f, more := frames.Next()
		if f.File != "" && f.File != implementationFile && !strings.HasPrefix(f.Function, "runtime.") {
			return fmt.Sprintf("%s:%d:0", f.File, f.Line)
		}
		if !more {
			break
		}
	}
	return "?"
}
func panicMessage(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case error:
		return v.Error()
	default:
		return "<non-string panic payload>"
	}
}
func (l *Logger) report(what string, value any) {
	message := panicMessage(value)
	at := panicSite()
	if s := l.admit(at, message); s != nil {
		repeats := ""
		if s.repeats > 0 {
			repeats = fmt.Sprintf(" · %d repeat(s) at this site since the last entry (%d distinct message(s))", s.repeats, s.distinct)
		}
		stack := l.backtrace()
		stamp := l.now().Unix()
		if stamp < 0 {
			stamp = 0
		}
		line := fmt.Sprintf("=== panic at unix %d · v%s · thread '<unnamed>'%s\n%s\n  at %s\n%s\n\n", stamp, l.version, repeats, message, at, stack)
		l.writeMu.Lock()
		l.appendLocked(line)
		_, _ = fmt.Fprintf(l.stderr, "panic: %s\n%s", message, stack)
		l.writeMu.Unlock()
	}
	if l.admit("contained\x00"+what, "") != nil {
		l.Append(fmt.Sprintf("=== contained: panic in %s callback (skipped)\n\n", what))
	}
}

// Guard corresponds to catch_unwind at source menu/run-event boundaries. Work
// outside this explicit callback is untouched, including intentional panics.
func (l *Logger) Guard(what string, f func()) (completed bool) {
	if l == nil {
		f()
		return true
	}
	defer func() {
		if value := recover(); value != nil {
			l.report(what, value)
			completed = false
		}
	}()
	f()
	return true
}

// Recover is used only as a direct defer in an explicitly selected native
// callback. Keeping recover in this frame also retains the original panic site.
func (l *Logger) Recover(what string) {
	if value := recover(); value != nil {
		if l == nil {
			panic(value)
		}
		l.report(what, value)
	}
}
func Value[T any](l *Logger, what string, f func() T) (value T, completed bool) {
	completed = l.Guard(what, func() { value = f() })
	return
}
