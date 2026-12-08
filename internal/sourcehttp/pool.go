package sourcehttp

import (
	"errors"
	"io"
	"net/http"
	"otto/internal/netguard"
	"sync"
	"time"

	"golang.org/x/net/http2"
	legacyhttp2 "otto/third_party/http2-v0.61.0/http2"
)

// sourceHTTPPool owns public Go1.27 ClientConns, whose HTTP/1 RoundTrip sends
// once. The factory retains all dial/TLS/proxy/guard authority; this layer sees
// only an opaque route key and read-only protocol/write observations.
type Pool struct {
	factory                netguard.ClientConnFactory
	mu                     sync.Mutex
	connections            map[string][]*sourceHTTPConnection
	closeIdle              bool
	idleTTL                time.Duration
	preserveEmptyUserAgent bool
}

// Select only the reviewed private leaf; netguard retains private transport,
// proxy, TLS and dial authority in both local and guarded factory construction.
const HTTP2Implementation = netguard.ExperimentalPinnedHTTP2

func ConnectionFactory(owned *http.Transport) netguard.ClientConnFactory {
	return ConnectionFactoryWithOptions(owned, Options{})
}

func ConnectionFactoryWithOptions(owned *http.Transport, options Options) netguard.ClientConnFactory {
	return netguard.NewClientConnFactoryWithOptions(owned, netguard.ConnectionFactoryOptions{HTTP2Implementation: HTTP2Implementation, PreserveEmptyUserAgent: options.PreserveEmptyUserAgent})
}

func sourceHTTP2Retry(err error) bool {
	var stream legacyhttp2.StreamError
	if errors.As(err, &stream) && stream.Code == legacyhttp2.ErrCodeRefusedStream {
		return true
	}
	// Preserve compatibility for native public ClientConn component fixtures.
	var native http2.StreamError
	if errors.As(err, &native) && native.Code == http2.ErrCodeRefusedStream {
		return true
	}
	var proof *legacyhttp2.UnprocessedPeerGoAwayError
	return errors.As(err, &proof) && proof.Code == legacyhttp2.ErrCodeNo && proof.StreamID > proof.LastStreamID
}

type sourceHTTPConnection struct {
	native  netguard.ClientConnection
	key     string
	used    time.Time
	success bool
	timer   *time.Timer
}

func (p *Pool) acquire(request *http.Request) (*sourceHTTPConnection, bool, error) {
	key, dial, err := p.factory(request)
	if err != nil {
		return nil, false, err
	}
	p.mu.Lock()
	for _, entry := range p.connections[key] {
		if entry.native.Conn.Err() == nil && entry.native.Conn.Reserve() == nil {
			if entry.timer != nil {
				entry.timer.Stop()
				entry.timer = nil
			}
			entry.used = time.Now()
			reused := entry.success
			p.mu.Unlock()
			return entry, reused, nil
		}
	}
	p.mu.Unlock()
	native, err := dial(request.Context())
	if err != nil {
		return nil, false, err
	}
	if native.Conn == nil || native.WrittenBytes == nil {
		if native.Conn != nil {
			_ = native.Conn.Close()
		}
		return nil, false, errors.New("API-client connection factory returned incomplete ownership observations")
	}
	if err = native.Conn.Reserve(); err != nil {
		_ = native.Conn.Close()
		return nil, false, err
	}
	entry := &sourceHTTPConnection{native: native, key: key, used: time.Now()}
	p.mu.Lock()
	p.connections[key] = append(p.connections[key], entry)
	p.mu.Unlock()
	return entry, false, nil
}

func (p *Pool) removeLocked(entry *sourceHTTPConnection) {
	if entry.timer != nil {
		entry.timer.Stop()
		entry.timer = nil
	}
	entries := p.connections[entry.key]
	for i, candidate := range entries {
		if candidate == entry {
			entries = append(entries[:i], entries[i+1:]...)
			break
		}
	}
	if len(entries) == 0 {
		delete(p.connections, entry.key)
	} else {
		p.connections[entry.key] = entries
	}
}

func (p *Pool) idle(entry *sourceHTTPConnection, success bool) {
	p.mu.Lock()
	entry.used = time.Now()
	entry.success = entry.success || success
	if entry.native.Conn.Err() != nil {
		p.removeLocked(entry)
		p.mu.Unlock()
		return
	}
	if p.closeIdle && entry.native.Conn.InFlight() == 0 {
		p.removeLocked(entry)
		p.mu.Unlock()
		_ = entry.native.Conn.Close()
		return
	}
	if entry.timer != nil {
		entry.timer.Stop()
	}
	entry.timer = time.AfterFunc(p.idleTTL, func() { p.expire(entry) })
	p.mu.Unlock()
}

func (p *Pool) expire(entry *sourceHTTPConnection) {
	p.mu.Lock()
	// A stopped timer callback can already be running; a later acquire or
	// completion owns the new timestamp/reservation and must survive it.
	if entry.native.Conn.InFlight() != 0 {
		entry.timer = time.AfterFunc(p.idleTTL, func() { p.expire(entry) })
		p.mu.Unlock()
		return
	}
	if time.Since(entry.used) < p.idleTTL {
		p.mu.Unlock()
		return
	}
	p.removeLocked(entry)
	p.mu.Unlock()
	_ = entry.native.Conn.Close()
}

func (p *Pool) CloseIdleConnections() {
	p.mu.Lock()
	p.closeIdle = true
	var close []*sourceHTTPConnection
	for _, entries := range p.connections {
		for _, entry := range append([]*sourceHTTPConnection(nil), entries...) {
			if entry.native.Conn.InFlight() == 0 {
				p.removeLocked(entry)
				close = append(close, entry)
			}
		}
	}
	p.mu.Unlock()
	for _, entry := range close {
		_ = entry.native.Conn.Close()
	}
}

func (p *Pool) RoundTrip(request *http.Request) (*http.Response, error) {
	p.mu.Lock()
	p.closeIdle = false
	p.mu.Unlock()
	current := request
	for attempt := 0; ; attempt++ {
		entry, reused, err := p.acquire(current)
		if err != nil {
			return nil, err
		}
		before := entry.native.WrittenBytes()
		wire := current
		// Go's H1 encoder omits a canonical empty User-Agent. A valid lowercase
		// field uses its ordinary header writer; the nil canonical entry suppresses
		// its generated default. Clone only after actual protocol selection so H2
		// receives the original map and callers/redirects retain their own headers.
		if p.preserveEmptyUserAgent && entry.native.NegotiatedProtocol != "h2" {
			if values, ok := current.Header["User-Agent"]; ok && len(values) > 0 && values[0] == "" {
				wire = current.Clone(current.Context())
				wire.Header["User-Agent"] = nil
				wire.Header["user-agent"] = append([]string(nil), values...)
			}
		}
		response, err := entry.native.Conn.RoundTrip(wire)
		if err == nil {
			response.Body = &sourceHTTPBody{ReadCloser: response.Body, finish: func() { p.idle(entry, true) }}
			return response, nil
		}
		p.idle(entry, false)
		if current.Context().Err() != nil || attempt >= 2 {
			return nil, err
		}
		retry := false
		if entry.native.NegotiatedProtocol == "h2" {
			retry = sourceHTTP2Retry(err)
		} else {
			// Only an already-used H1 connection can be a stale idle socket.
			// Raw TLS cleanup/control writes can make this conservative:
			// an ambiguous nonzero delta fails rather than replaying.
			after := entry.native.WrittenBytes()
			retry = reused && before != netguard.UnknownWrittenBytes && after != netguard.UnknownWrittenBytes && after == before
		}
		if !retry {
			return nil, err
		}
		copy := request.Clone(request.Context())
		if request.Body != nil && request.Body != http.NoBody {
			if request.GetBody == nil {
				return nil, err
			}
			copy.Body, err = request.GetBody()
			if err != nil {
				return nil, err
			}
		}
		current = copy
	}
}

type sourceHTTPBody struct {
	io.ReadCloser
	once   sync.Once
	finish func()
}

func (b *sourceHTTPBody) Read(raw []byte) (int, error) {
	n, err := b.ReadCloser.Read(raw)
	if err != nil {
		b.once.Do(b.finish)
	}
	return n, err
}
func (b *sourceHTTPBody) Close() error {
	err := b.ReadCloser.Close()
	// H2 EOF can precede its asynchronous stream accounting. Closing the
	// body gives the pool another observation after cleanup has completed.
	b.finish()
	return err
}
