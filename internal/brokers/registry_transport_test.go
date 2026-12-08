package brokers

import (
	"compress/gzip"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// This peer implements only real SOCKS framing and byte forwarding to owned
// loopback listeners. Provider HTTP responses come from the independent server.
func registrySOCKSFixture(t *testing.T, targets map[string]string, stall bool) (string, <-chan string, <-chan struct{}) {
	address, requests, closed, _ := registrySOCKSFixtureOwned(t, targets, stall)
	return address, requests, closed
}
func registrySOCKSFixtureOwned(t *testing.T, targets map[string]string, stall bool) (string, <-chan string, <-chan struct{}, func()) {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	requests := make(chan string, 32)
	closed := make(chan struct{}, 32)
	var mu sync.Mutex
	connections := map[net.Conn]bool{}
	var wg sync.WaitGroup
	stopping := false
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			if stopping {
				mu.Unlock()
				conn.Close()
				return
			}
			connections[conn] = true
			wg.Add(1)
			mu.Unlock()
			go func() {
				defer wg.Done()
				defer conn.Close()
				defer func() { mu.Lock(); delete(connections, conn); mu.Unlock(); closed <- struct{}{} }()
				var greeting [2]byte
				if _, err := io.ReadFull(conn, greeting[:]); err != nil {
					return
				}
				methods := make([]byte, greeting[1])
				if _, err := io.ReadFull(conn, methods); err != nil {
					return
				}
				if stall {
					requests <- "stalled greeting"
					io.Copy(io.Discard, conn)
					return
				}
				if _, err = conn.Write([]byte{5, 0}); err != nil {
					return
				}
				var head [4]byte
				if _, err = io.ReadFull(conn, head[:]); err != nil {
					return
				}
				if head[0] != 5 || head[1] != 1 {
					t.Error("SOCKS command", head)
					return
				}
				var host string
				switch head[3] {
				case 3:
					var size [1]byte
					if _, err = io.ReadFull(conn, size[:]); err != nil {
						return
					}
					name := make([]byte, size[0])
					if _, err = io.ReadFull(conn, name); err != nil {
						return
					}
					host = string(name)
				case 1:
					var ip [4]byte
					if _, err = io.ReadFull(conn, ip[:]); err != nil {
						return
					}
					host = net.IP(ip[:]).String()
				default:
					t.Error("SOCKS address", head[3])
					return
				}
				var port [2]byte
				if _, err = io.ReadFull(conn, port[:]); err != nil {
					return
				}
				address := net.JoinHostPort(host, fmt.Sprint(binary.BigEndian.Uint16(port[:])))
				requests <- address
				target, ok := targets[address]
				if !ok {
					t.Error("unexpected SOCKS target", address)
					return
				}
				upstream, err := net.DialTimeout("tcp4", target, time.Second)
				if err != nil {
					t.Error(err)
					return
				}
				defer upstream.Close()
				mu.Lock()
				if stopping {
					mu.Unlock()
					return
				}
				connections[upstream] = true
				mu.Unlock()
				defer func() { mu.Lock(); delete(connections, upstream); mu.Unlock() }()
				if _, err = conn.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0}); err != nil {
					return
				}
				done := make(chan struct{}, 2)
				go func() { io.Copy(upstream, conn); done <- struct{}{} }()
				go func() { io.Copy(conn, upstream); done <- struct{}{} }()
				<-done
				conn.Close()
				upstream.Close()
				<-done
			}()
		}
	}()
	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() {
			mu.Lock()
			stopping = true
			listener.Close()
			for conn := range connections {
				conn.Close()
			}
			mu.Unlock()
			wg.Wait()
		})
	}
	t.Cleanup(stop)
	return "socks5h://" + listener.Addr().String(), requests, closed, stop
}

func TestRegistryActualSOCKSAuthRedirectAndShutdown(t *testing.T) {
	entered := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, ok := r.BasicAuth()
		if !ok || user != "fixture-user" || password != "fixture-pass" {
			t.Error("tunneled credentials changed")
		}
		switch r.URL.Path {
		case "/schemas/ids/1":
			fmt.Fprint(w, `{"schema":"\"string\""}`)
		case "/schemas/ids/2":
			w.Header().Set("Location", "http://127.0.0.1:9/private")
			w.WriteHeader(302)
		case "/schemas/ids/3":
			close(entered)
			<-r.Context().Done()
		}
	}))
	defer server.Close()
	u, _ := url.Parse(server.URL)
	socks, requests, closed := registrySOCKSFixture(t, map[string]string{"registry.private.fixture:8081": u.Host}, false)
	user, password := "fixture-user", "fixture-pass"
	reg, err := NewSchemaRegistry("http://registry.private.fixture:8081/", &user, &password, false, &socks, RegistryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Close()
	schema, err := reg.SchemaByID(context.Background(), 1)
	if err != nil || schema != `"string"` {
		t.Fatal(schema, err)
	}
	select {
	case got := <-requests:
		if got != "registry.private.fixture:8081" {
			t.Fatal(got)
		}
	case <-time.After(time.Second):
		t.Fatal("SOCKS did not receive remote name")
	}
	if _, err = reg.SchemaByID(context.Background(), 2); err == nil || !strings.Contains(err.Error(), "302 Found") {
		t.Fatal("source redirect literal guard was bypassed", err)
	}
	done := make(chan error, 1)
	go func() { _, err := reg.SchemaByID(context.Background(), 3); done <- err }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("HTTP request never reached private peer")
	}
	joined := make(chan struct{})
	go func() { reg.Close(); close(joined) }()
	select {
	case <-joined:
	case <-time.After(time.Second):
		t.Fatal("registry Close did not join request")
	}
	if err = <-done; err == nil {
		t.Fatal("cancelled request succeeded")
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("SOCKS socket not closed")
	}
}

func TestRegistryCloseCancelsDetachedSOCKSHandshake(t *testing.T) {
	socks, requests, closed := registrySOCKSFixture(t, nil, true)
	reg, err := NewSchemaRegistry("http://registry.private.fixture:8081", nil, nil, false, &socks, RegistryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Close()
	requestDone := make(chan error, 1)
	go func() { _, err := reg.SchemaByID(context.Background(), 1); requestDone <- err }()
	select {
	case <-requests:
	case <-time.After(time.Second):
		t.Fatal("SOCKS handshake never began")
	}
	joined := make(chan struct{})
	go func() { reg.Close(); close(joined) }()
	select {
	case <-joined:
	case <-time.After(time.Second):
		t.Fatal("Close left stalled handshake alive")
	}
	if err = <-requestDone; err == nil {
		t.Fatal("stalled request succeeded")
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("detached SOCKS dial leaked socket")
	}
}

func TestRegistryFailureTTLsInvalidSchemaAndStrictFields(t *testing.T) {
	reg, hits := registryHTTPFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/schemas/ids/1":
			w.WriteHeader(404)
		case "/schemas/ids/2":
			w.WriteHeader(503)
		case "/schemas/ids/3":
			fmt.Fprint(w, `{"schema":"\"not_a_primitive\""}`)
		case "/schemas/ids/4":
			fmt.Fprint(w, `{"schema":"\ud800"}`)
		case "/subjects/x/versions/latest":
			fmt.Fprint(w, `{"subject":"x","version":2147483648,"id":1,"schema":"\"int\""}`)
		case "/compatibility/subjects/x/versions/latest":
			fmt.Fprint(w, `{"is_compatible":true,"messages":null}`)
		}
	})
	ctx := context.Background()
	for _, id := range []int32{1, 2, 3, 4} {
		if _, err := reg.ParsedSchemaByID(ctx, id); err == nil {
			t.Fatal(id)
		}
		reg.mu.Lock()
		until := reg.negative[id].until
		reg.mu.Unlock()
		remaining := time.Until(until)
		want := time.Minute
		if id == 2 || id == 4 {
			want = 10 * time.Second
		}
		if remaining > want || remaining < want-time.Second {
			t.Fatal(id, remaining, want)
		}
	}
	before := hits.Load()
	reg.mu.Lock()
	reg.negative[3] = registryFailure{until: time.Now()}
	reg.mu.Unlock()
	if _, err := reg.ParsedSchemaByID(ctx, 3); err == nil {
		t.Fatal("invalid cached document became valid")
	}
	if hits.Load() != before {
		t.Fatal("source retains the fetched invalid schema document")
	}
	if _, err := reg.SubjectVersionDetail(ctx, "x", "latest"); err == nil {
		t.Fatal("out-of-range source i32 accepted")
	}
	if _, err := reg.CheckCompatibility(ctx, "x", CompatCheckReq{Schema: `"int"`}); err == nil {
		t.Fatal("source nonoptional messages accepted null")
	}
}

func TestRegistryCallerCancellationDoesNotBecomeCachedProviderFailure(t *testing.T) {
	entered := make(chan struct{})
	var calls atomic.Int32
	reg, _ := registryHTTPFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(entered)
			<-r.Context().Done()
			return
		}
		fmt.Fprint(w, `{"schema":"\"string\""}`)
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := reg.SchemaByID(ctx, 1); done <- err }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("request did not start")
	}
	cancel()
	if err := <-done; err == nil {
		t.Fatal("cancelled request succeeded")
	}
	if schema, err := reg.SchemaByID(context.Background(), 1); err != nil || schema != `"string"` {
		t.Fatal("dropped request poisoned subsequent lookup", schema, err)
	}
	if calls.Load() != 2 {
		t.Fatal(calls.Load())
	}
}

func TestRegistryDoesNotNegotiateOrDecodeUnenabledSourceGzip(t *testing.T) {
	var encoding atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		encoding.Store(r.Header.Get("Accept-Encoding") != "")
		w.Header().Set("Content-Encoding", "gzip")
		compressed := gzip.NewWriter(w)
		fmt.Fprint(compressed, `{"schema":"\"string\""}`)
		compressed.Close()
	}))
	defer server.Close()
	u, _ := url.Parse(server.URL)
	socks, _, _ := registrySOCKSFixture(t, map[string]string{"registry.private.fixture:8081": u.Host}, false)
	reg, err := NewSchemaRegistry("http://registry.private.fixture:8081", nil, nil, false, &socks, RegistryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Close()
	_, err = reg.SchemaByID(context.Background(), 1)
	if err == nil || !strings.Contains(err.Error(), "error decoding response body") {
		t.Fatal("source reqwest has no gzip feature", err)
	}
	if encoding.Load() {
		t.Fatal("source does not advertise unenabled compression")
	}
}

func TestRegistryTunneledRedirectStillVetsHostnameAsSourceDoes(t *testing.T) {
	var redirected atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirected.Add(1)
		fmt.Fprint(w, `{"schema":"\"string\""}`)
	}))
	defer target.Close()
	targetURL, _ := url.Parse(target.URL)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "http://localhost:8082/private")
		w.WriteHeader(302)
	}))
	defer server.Close()
	base, _ := url.Parse(server.URL)
	socks, _, _ := registrySOCKSFixture(t, map[string]string{"registry.private.fixture:8081": base.Host, "localhost:8082": targetURL.Host}, false)
	reg, err := NewSchemaRegistry("http://registry.private.fixture:8081", nil, nil, false, &socks, RegistryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Close()
	_, err = reg.SchemaByID(context.Background(), 1)
	if err == nil || err.Error() != "upstream: schema registry returned 302 Found for id 1" {
		t.Fatal("source plain tunnel redirect policy must also resolve/vet hostname hops", err)
	}
	if redirected.Load() != 0 {
		t.Fatal("tunnel exception leaked into redirect hostname guard", redirected.Load())
	}
}
