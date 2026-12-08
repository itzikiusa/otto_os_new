package telemetryrequest

import (
	"bufio"
	"io"
	"net"
	"net/http"
)

// Each optional interface is exposed exactly when the original writer has it.
// Unwrap lets ResponseController reach original deadlines/full-duplex controls.
type responseWriter struct {
	http.ResponseWriter
	status    int
	committed bool
}

func (w *responseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *responseWriter) WriteHeader(code int) {
	if w.committed {
		return
	}
	if code >= 100 && code < 200 && code != http.StatusSwitchingProtocols {
		w.ResponseWriter.WriteHeader(code)
		return
	}
	w.status, w.committed = code, true
	w.ResponseWriter.WriteHeader(code)
}
func (w *responseWriter) Write(p []byte) (int, error) {
	if !w.committed {
		w.status, w.committed = http.StatusOK, true
	}
	return w.ResponseWriter.Write(p)
}

type flushInterface interface {
	http.Flusher
	FlushError() error
}
type flushCapability struct{ w *responseWriter }

func (c flushCapability) FlushError() error {
	if !c.w.committed {
		c.w.status, c.w.committed = http.StatusOK, true
	}
	return http.NewResponseController(c.w.ResponseWriter).Flush()
}
func (c flushCapability) Flush() { _ = c.FlushError() }

type hijackCapability struct{ w *responseWriter }

func (c hijackCapability) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return c.w.ResponseWriter.(http.Hijacker).Hijack()
}

type pushCapability struct{ w *responseWriter }

func (c pushCapability) Push(target string, o *http.PushOptions) error {
	return c.w.ResponseWriter.(http.Pusher).Push(target, o)
}

type closeCapability struct{ w *responseWriter }

func (c closeCapability) CloseNotify() <-chan bool {
	return c.w.ResponseWriter.(http.CloseNotifier).CloseNotify()
}

type readCapability struct{ w *responseWriter }

func (c readCapability) ReadFrom(r io.Reader) (int64, error) {
	if !c.w.committed {
		c.w.status, c.w.committed = http.StatusOK, true
	}
	return c.w.ResponseWriter.(io.ReaderFrom).ReadFrom(r)
}

// The cases are the finite combinations of the five standard capabilities.
// Their concrete types retain negative type assertions as well as positives.
func preserveCapabilities(w *responseWriter) http.ResponseWriter {
	bits := 0
	if _, ok := w.ResponseWriter.(http.Flusher); ok {
		bits |= 1
	}
	if _, ok := w.ResponseWriter.(http.Hijacker); ok {
		bits |= 2
	}
	if _, ok := w.ResponseWriter.(http.Pusher); ok {
		bits |= 4
	}
	if _, ok := w.ResponseWriter.(http.CloseNotifier); ok {
		bits |= 8
	}
	if _, ok := w.ResponseWriter.(io.ReaderFrom); ok {
		bits |= 16
	}
	switch bits {
	case 1:
		return struct {
			*responseWriter
			flushInterface
		}{w, flushCapability{w}}
	case 2:
		return struct {
			*responseWriter
			http.Hijacker
		}{w, hijackCapability{w}}
	case 3:
		return struct {
			*responseWriter
			flushInterface
			http.Hijacker
		}{w, flushCapability{w}, hijackCapability{w}}
	case 4:
		return struct {
			*responseWriter
			http.Pusher
		}{w, pushCapability{w}}
	case 5:
		return struct {
			*responseWriter
			flushInterface
			http.Pusher
		}{w, flushCapability{w}, pushCapability{w}}
	case 6:
		return struct {
			*responseWriter
			http.Hijacker
			http.Pusher
		}{w, hijackCapability{w}, pushCapability{w}}
	case 7:
		return struct {
			*responseWriter
			flushInterface
			http.Hijacker
			http.Pusher
		}{w, flushCapability{w}, hijackCapability{w}, pushCapability{w}}
	case 8:
		return struct {
			*responseWriter
			http.CloseNotifier
		}{w, closeCapability{w}}
	case 9:
		return struct {
			*responseWriter
			flushInterface
			http.CloseNotifier
		}{w, flushCapability{w}, closeCapability{w}}
	case 10:
		return struct {
			*responseWriter
			http.Hijacker
			http.CloseNotifier
		}{w, hijackCapability{w}, closeCapability{w}}
	case 11:
		return struct {
			*responseWriter
			flushInterface
			http.Hijacker
			http.CloseNotifier
		}{w, flushCapability{w}, hijackCapability{w}, closeCapability{w}}
	case 12:
		return struct {
			*responseWriter
			http.Pusher
			http.CloseNotifier
		}{w, pushCapability{w}, closeCapability{w}}
	case 13:
		return struct {
			*responseWriter
			flushInterface
			http.Pusher
			http.CloseNotifier
		}{w, flushCapability{w}, pushCapability{w}, closeCapability{w}}
	case 14:
		return struct {
			*responseWriter
			http.Hijacker
			http.Pusher
			http.CloseNotifier
		}{w, hijackCapability{w}, pushCapability{w}, closeCapability{w}}
	case 15:
		return struct {
			*responseWriter
			flushInterface
			http.Hijacker
			http.Pusher
			http.CloseNotifier
		}{w, flushCapability{w}, hijackCapability{w}, pushCapability{w}, closeCapability{w}}
	case 16:
		return struct {
			*responseWriter
			io.ReaderFrom
		}{w, readCapability{w}}
	case 17:
		return struct {
			*responseWriter
			flushInterface
			io.ReaderFrom
		}{w, flushCapability{w}, readCapability{w}}
	case 18:
		return struct {
			*responseWriter
			http.Hijacker
			io.ReaderFrom
		}{w, hijackCapability{w}, readCapability{w}}
	case 19:
		return struct {
			*responseWriter
			flushInterface
			http.Hijacker
			io.ReaderFrom
		}{w, flushCapability{w}, hijackCapability{w}, readCapability{w}}
	case 20:
		return struct {
			*responseWriter
			http.Pusher
			io.ReaderFrom
		}{w, pushCapability{w}, readCapability{w}}
	case 21:
		return struct {
			*responseWriter
			flushInterface
			http.Pusher
			io.ReaderFrom
		}{w, flushCapability{w}, pushCapability{w}, readCapability{w}}
	case 22:
		return struct {
			*responseWriter
			http.Hijacker
			http.Pusher
			io.ReaderFrom
		}{w, hijackCapability{w}, pushCapability{w}, readCapability{w}}
	case 23:
		return struct {
			*responseWriter
			flushInterface
			http.Hijacker
			http.Pusher
			io.ReaderFrom
		}{w, flushCapability{w}, hijackCapability{w}, pushCapability{w}, readCapability{w}}
	case 24:
		return struct {
			*responseWriter
			http.CloseNotifier
			io.ReaderFrom
		}{w, closeCapability{w}, readCapability{w}}
	case 25:
		return struct {
			*responseWriter
			flushInterface
			http.CloseNotifier
			io.ReaderFrom
		}{w, flushCapability{w}, closeCapability{w}, readCapability{w}}
	case 26:
		return struct {
			*responseWriter
			http.Hijacker
			http.CloseNotifier
			io.ReaderFrom
		}{w, hijackCapability{w}, closeCapability{w}, readCapability{w}}
	case 27:
		return struct {
			*responseWriter
			flushInterface
			http.Hijacker
			http.CloseNotifier
			io.ReaderFrom
		}{w, flushCapability{w}, hijackCapability{w}, closeCapability{w}, readCapability{w}}
	case 28:
		return struct {
			*responseWriter
			http.Pusher
			http.CloseNotifier
			io.ReaderFrom
		}{w, pushCapability{w}, closeCapability{w}, readCapability{w}}
	case 29:
		return struct {
			*responseWriter
			flushInterface
			http.Pusher
			http.CloseNotifier
			io.ReaderFrom
		}{w, flushCapability{w}, pushCapability{w}, closeCapability{w}, readCapability{w}}
	case 30:
		return struct {
			*responseWriter
			http.Hijacker
			http.Pusher
			http.CloseNotifier
			io.ReaderFrom
		}{w, hijackCapability{w}, pushCapability{w}, closeCapability{w}, readCapability{w}}
	case 31:
		return struct {
			*responseWriter
			flushInterface
			http.Hijacker
			http.Pusher
			http.CloseNotifier
			io.ReaderFrom
		}{w, flushCapability{w}, hijackCapability{w}, pushCapability{w}, closeCapability{w}, readCapability{w}}
	default:
		return w
	}
}
