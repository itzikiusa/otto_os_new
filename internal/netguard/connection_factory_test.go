package netguard

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

type factoryFixtureTransport struct {
	factory     ClientConnFactory
	observe     func(string, ClientConnection)
	mu          sync.Mutex
	connections []*http.ClientConn
}

func (t *factoryFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	key, dial, err := t.factory(r)
	if err != nil {
		return nil, err
	}
	connection, err := dial(r.Context())
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	t.connections = append(t.connections, connection.Conn)
	t.mu.Unlock()
	if t.observe != nil {
		t.observe(key, connection)
	}
	return connection.Conn.RoundTrip(r)
}
func (t *factoryFixtureTransport) CloseIdleConnections() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, conn := range t.connections {
		conn.Close()
	}
	t.connections = nil
}

func TestConnectionFactoryRetainsTLSGuardAndNegotiation(t *testing.T) {
	for _, h2 := range []bool{false, true} {
		for _, implementation := range []HTTP2Implementation{NativeHTTP2, ExperimentalPinnedHTTP2} {
			for _, skip := range []bool{false, true} {
				fixture := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Host != "public.example" || r.TLS.ServerName != "public.example" {
						t.Error("authority changed")
					}
					io.WriteString(w, "fixture")
				}))
				fixture.EnableHTTP2 = h2
				fixture.Config.ErrorLog = log.New(io.Discard, "", 0)
				fixture.StartTLS()
				g := guardWith("8.8.8.8")
				var seen, created int
				g.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
					if address != "8.8.8.8:443" {
						t.Errorf("dial not vetted %s", address)
					}
					return (&net.Dialer{}).DialContext(ctx, network, fixture.Listener.Addr().String())
				}
				client := g.NewClientWithOptions(ClientOptions{SkipTLSVerification: skip, HTTP2Implementation: implementation, ConnectionPool: func(factory ClientConnFactory) http.RoundTripper {
					created++
					return &factoryFixtureTransport{factory: factory, observe: func(key string, conn ClientConnection) {
						seen++
						if len(key) != 64 {
							t.Error("key must be opaque SHA256")
						}
						if h2 && conn.NegotiatedProtocol != "h2" {
							t.Error("H2 negotiation lost", conn.NegotiatedProtocol)
						}
						if !h2 && conn.WrittenBytes() != 0 {
							t.Error("handshake bytes entered HTTP meter")
						}
					}}
				}})
				response, err := client.Get("https://public.example/")
				if skip {
					if err != nil {
						t.Fatal(err)
					}
					io.Copy(io.Discard, response.Body)
					response.Body.Close()
					if seen != 1 {
						t.Fatal("factory not used", seen)
					}
				} else if err == nil {
					response.Body.Close()
					t.Fatal("default TLS accepted self-signed fixture")
				}
				if created != 1 {
					t.Fatal("factory not built once")
				}
				if _, err = client.Get("https://127.0.0.1/private"); err == nil {
					t.Fatal("literal guard bypassed")
				}
				client.CloseIdleConnections()
				fixture.Close()
			}
		}
	}
}
func TestConnectionFactoryBindsActualPortSensitiveProxyAndOpaqueKey(t *testing.T) {
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host != "public.example:8088" {
			t.Error("target changed", r.URL.Host)
		}
		io.WriteString(w, "one")
	}))
	defer first.Close()
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "two") }))
	defer second.Close()
	p1, _ := url.Parse(first.URL)
	p2, _ := url.Parse(second.URL)
	p2.User = url.UserPassword("fixture", "synthetic-proxy-secret")
	g := guardWith("8.8.8.8")
	g.Proxy = func(r *http.Request) (*url.URL, error) {
		if r.URL.Host != "public.example:8088" {
			return nil, errors.New("proxy selection lost target port")
		}
		if r.URL.Path == "/two" {
			return p2, nil
		}
		return p1, nil
	}
	var keys []string
	client := g.NewClientWithOptions(ClientOptions{HTTP2Implementation: ExperimentalPinnedHTTP2, ConnectionPool: func(factory ClientConnFactory) http.RoundTripper {
		return &factoryFixtureTransport{factory: factory, observe: func(key string, c ClientConnection) {
			keys = append(keys, key)
			if strings.Contains(key, "synthetic") {
				t.Error("proxy credential in pool key")
			}
		}}
	}})
	defer client.CloseIdleConnections()
	for _, path := range []string{"/one", "/one-again", "/two"} {
		response, err := client.Get("http://public.example:8088" + path)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(response.Body)
		response.Body.Close()
		want := "one"
		if path == "/two" {
			want = "two"
		}
		if string(raw) != want {
			t.Fatal("proxy decision changed", string(raw))
		}
	}
	if len(keys) != 3 || keys[0] != keys[1] || keys[0] == keys[2] {
		t.Fatal("actual proxy identity not in pool key")
	}
}

func TestOwnedConnectionFactoryCustomTLSDialNeverReportsUndelivered(t *testing.T) {
	for _, implementation := range []HTTP2Implementation{NativeHTTP2, ExperimentalPinnedHTTP2} {
		fixture := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "delivered") }))
		defer fixture.Close()
		transport := &http.Transport{DialTLSContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			return (&tls.Dialer{Config: &tls.Config{InsecureSkipVerify: true}}).DialContext(ctx, network, fixture.Listener.Addr().String())
		}}
		originalDial := reflect.ValueOf(transport.DialTLSContext).Pointer()
		factory := NewClientConnFactoryWithOptions(transport, ConnectionFactoryOptions{HTTP2Implementation: implementation})
		request, _ := http.NewRequest("GET", "https://fixture.example/", nil)
		_, dial, err := factory(request)
		if err != nil {
			t.Fatal(err)
		}
		connection, err := dial(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		defer connection.Conn.Close()
		response, err := connection.Conn.RoundTrip(request)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, response.Body)
		response.Body.Close()
		if connection.WrittenBytes() == 0 {
			t.Fatal("custom TLS bypass reported delivered request as zero bytes")
		}
		if reflect.ValueOf(transport.DialTLSContext).Pointer() != originalDial || transport.DialContext != nil || transport.Proxy != nil {
			t.Fatal("caller transport mutated")
		}
	}
}

func TestOwnedConnectionFactoryInvalidInputs(t *testing.T) {
	for _, transport := range []*http.Transport{nil, {}} {
		factory := NewClientConnFactory(transport)
		for _, request := range []*http.Request{nil, {}, {URL: &url.URL{Scheme: "file", Host: "fixture"}}} {
			if _, _, err := factory(request); err == nil {
				t.Fatal("invalid factory input accepted")
			}
		}
	}
	factory := NewClientConnFactory(&http.Transport{})
	request, _ := http.NewRequest("GET", "http://fixture.example/", nil)
	_, dial, err := factory(request)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = dial(nil); err == nil {
		t.Fatal("nil context accepted")
	}
}

func TestWriteObservationFreezesFailureAndCloseInterrupts(t *testing.T) {
	underlying := &observationFixtureConn{entered: make(chan struct{}), closed: make(chan struct{})}
	observation := &wireObservation{}
	conn := &observedConn{Conn: underlying, observation: observation}
	done := make(chan struct{})
	go func() { defer close(done); conn.Write([]byte("request")) }()
	<-underlying.entered
	closed := make(chan struct{})
	go func() { conn.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("Close blocked behind Write meter")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Close did not interrupt Write")
	}
	if observation.bytes() != 3 {
		t.Fatal("failed partial write not counted", observation.bytes())
	}
	conn.Write([]byte("cleanup"))
	if observation.bytes() != 3 {
		t.Fatal("post-failure cleanup counted", observation.bytes())
	}
}

type observationFixtureConn struct {
	net.Conn
	entered, closed chan struct{}
	writes          int
}

func (c *observationFixtureConn) Write(p []byte) (int, error) {
	c.writes++
	if c.writes == 1 {
		close(c.entered)
		<-c.closed
		return 3, io.ErrClosedPipe
	}
	return len(p), nil
}
func (c *observationFixtureConn) Close() error { close(c.closed); return nil }

func TestExperimentalOwnedFactoryRegistersAfterCloneAndKeepsCallerTLS(t *testing.T) {
	fixture := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "fixture") }))
	fixture.EnableHTTP2 = true
	fixture.StartTLS()
	defer fixture.Close()
	original := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, ForceAttemptHTTP2: true}
	factory := NewClientConnFactoryWithOptions(original, ConnectionFactoryOptions{HTTP2Implementation: ExperimentalPinnedHTTP2})
	request, _ := http.NewRequest("GET", fixture.URL, nil)
	_, dial, err := factory(request)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := dial(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Conn.Close()
	response, err := connection.Conn.RoundTrip(request)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if response.ProtoMajor != 2 || connection.NegotiatedProtocol != "h2" {
		t.Fatal("candidate H2 lost", response.Proto, connection.NegotiatedProtocol)
	}
	if len(original.TLSClientConfig.NextProtos) != 0 || original.TLSNextProto != nil {
		t.Fatal("caller TLS registration mutated")
	}
	invalid := NewClientConnFactoryWithOptions(original, ConnectionFactoryOptions{HTTP2Implementation: HTTP2Implementation(255)})
	if _, _, err = invalid(request); err == nil {
		t.Fatal("unknown implementation silently selected")
	}
}

func TestOwnedFactoryPreservesLegacyDialConfiguration(t *testing.T) {
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "legacy-dial") }))
	defer fixture.Close()
	var called int
	transport := &http.Transport{Dial: func(network, address string) (net.Conn, error) {
		called++
		if address != "127.0.0.1:1" {
			t.Errorf("destination changed %s", address)
		}
		return net.Dial(network, fixture.Listener.Addr().String())
	}}
	factory := NewClientConnFactory(transport)
	request, _ := http.NewRequest("GET", "http://127.0.0.1:1/", nil)
	_, dial, err := factory(request)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := dial(context.Background())
	if err != nil {
		t.Fatal("legacy Dial configuration ignored", err)
	}
	defer connection.Conn.Close()
	response, err := connection.Conn.RoundTrip(request)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if called != 1 {
		t.Fatal("legacy Dial not used", called)
	}
	if connection.WrittenBytes() == 0 {
		t.Fatal("legacy Dial bypassed meter")
	}
}

func TestExperimentalFactoryDoesNotAppendIntoCallerALPNBacking(t *testing.T) {
	backing := []string{"h2", "caller-owned-spare"}
	transport := &http.Transport{TLSClientConfig: &tls.Config{NextProtos: backing[:1]}}
	factory := NewClientConnFactoryWithOptions(transport, ConnectionFactoryOptions{HTTP2Implementation: ExperimentalPinnedHTTP2})
	request, _ := http.NewRequest("GET", "https://127.0.0.1:1/", nil)
	if _, _, err := factory(request); err != nil {
		t.Fatal(err)
	}
	if backing[1] != "caller-owned-spare" || len(transport.TLSClientConfig.NextProtos) != 1 || transport.TLSNextProto != nil {
		t.Fatal("caller ALPN storage mutated", backing)
	}
}
