//go:build network_runtime

package daemon

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"testing"
	"time"

	ws "github.com/gorilla/websocket"
	"otto/internal/auth"
	"otto/internal/config"
	"otto/internal/identity"
	"otto/internal/settings"
	"otto/internal/state"
)

// ROOT ONLY: unlike the injected-listener leaf tests, this enables the real
// additional IPv4 wildcard TLS listener on an allocated port. The first guard
// precedes even fixture/profile/options construction. No installed profile,
// CLI, provider, native sampler or source daemon participates.
func TestCoordinatorNetworkActualServerTLSHealthEventsShutdown(t *testing.T) {
	if os.Getenv("OTTO_NETWORK_TEST_PROCESS") != "1" {
		t.Skip("root-only actual wildcard TLS Server gate; set OTTO_NETWORK_TEST_PROCESS=1 explicitly")
	}
	cfg := testConfig(t)
	seed, err := state.Open(context.Background(), cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	root, err := identity.New(seed).Create(context.Background(), "private-network-root", "fixture-not-a-login-password", "Private TLS Root", true)
	if err != nil {
		seed.Close()
		t.Fatal(err)
	}
	token, _, err := auth.New(seed).IssueAPIToken(context.Background(), root.ID, nil)
	if err != nil {
		seed.Close()
		t.Fatal(err)
	}
	err = settings.New(seed).Put(context.Background(), config.NetworkListenerSettingKey, json.RawMessage(`{"enabled":true,"port":0}`))
	if err != nil {
		seed.Close()
		t.Fatal(err)
	}
	if err = seed.Close(); err != nil {
		t.Fatal(err)
	}
	server, err := NewWithOptions(cfg, privateFixtureBootOptions(t))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Run(ctx); close(done) }()
	var socket *ws.Conn
	defer func() {
		cancel()
		// Cleanup may close it after a failed assertion; the success path below must
		// observe Run completion while the client socket is deliberately still open.
		if socket != nil {
			_ = socket.Close()
		}
		select {
		case <-done:
		case <-time.After(8 * time.Second):
			t.Error("root fixture cleanup could not join owned Server")
		}
	}()
	select {
	case <-server.Ready():
	case err := <-done:
		t.Fatal("actual Server boot failed", err)
	case <-time.After(20 * time.Second):
		t.Fatal("actual Server startup timeout")
	}
	server.mu.RLock()
	networkOwner := server.network
	server.mu.RUnlock()
	if networkOwner == nil {
		t.Fatal("Server did not retain actual network owner")
	}
	wildcard, port, err := net.SplitHostPort(networkOwner.Address())
	if err != nil {
		t.Fatal(err)
	}
	assigned, err := strconv.ParseUint(port, 10, 16)
	if err != nil || assigned == 0 || wildcard != "0.0.0.0" {
		t.Fatal("not the real allocated IPv4 wildcard listener", networkOwner.Address(), err)
	}
	if configured, live := server.LivePort(); !live || configured != 0 {
		t.Fatal("source configured-port-zero quirk changed", configured, live)
	}
	if server.Address() == "" {
		t.Fatal("primary loopback lane missing")
	}
	certPEM, err := os.ReadFile(cfg.NetworkTLSFiles().CertPath)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(certPEM) {
		t.Fatal("private generated certificate PEM cannot be trusted")
	}
	tlsConfig := &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	transport := &http.Transport{TLSClientConfig: tlsConfig, ForceAttemptHTTP2: true}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 4 * time.Second}
	address := net.JoinHostPort("127.0.0.1", port)
	base := "https://" + address
	response, err := client.Get(base + "/api/v1/health")
	if err != nil {
		t.Fatal("trusted actual TLS health", err)
	}
	body, readErr := io.ReadAll(io.LimitReader(response.Body, 16*1024))
	_ = response.Body.Close()
	if readErr != nil || response.StatusCode != 200 || string(body) != `{"ok":true}` || response.TLS == nil {
		t.Fatal("actual HTTPS health", response.StatusCode, string(body), readErr)
	}
	if response.ProtoMajor != 2 || response.TLS.NegotiatedProtocol != "h2" {
		t.Fatal("actual source TLS HTTP/2 lane unavailable", response.Proto, response.TLS.NegotiatedProtocol)
	}
	meRequest, err := http.NewRequest("GET", base+"/api/v1/auth/me", nil)
	if err != nil {
		t.Fatal(err)
	}
	meRequest.Header.Set("Authorization", "Bearer "+token)
	response, err = client.Do(meRequest)
	if err != nil {
		t.Fatal(err)
	}
	var me struct {
		User struct {
			ID   string `json:"id"`
			Root bool   `json:"is_root"`
		} `json:"user"`
	}
	decodeErr := json.NewDecoder(response.Body).Decode(&me)
	_ = response.Body.Close()
	if decodeErr != nil || response.StatusCode != 200 || me.User.ID != root.ID || !me.User.Root {
		t.Fatal("seeded actual root token did not authenticate over TLS", response.StatusCode, decodeErr)
	}
	// net/http may add h2 to its TLS config; Gorilla performs an HTTP/1.1 upgrade.
	wsTLSConfig := tlsConfig.Clone()
	wsTLSConfig.NextProtos = []string{"http/1.1"}
	dialer := ws.Dialer{TLSClientConfig: wsTLSConfig, HandshakeTimeout: 4 * time.Second, Subprotocols: []string{"otto-bearer", token}}
	socket, response, err = dialer.Dial("wss://"+address+"/ws/events", nil)
	if err != nil {
		if response != nil {
			_ = response.Body.Close()
		}
		t.Fatal("authenticated actual TLS events upgrade", err)
	}
	if socket.Subprotocol() != "otto-bearer" {
		t.Fatal("actual source bearer protocol not selected")
	}
	_ = socket.SetWriteDeadline(time.Now().Add(4 * time.Second))
	_ = socket.SetReadDeadline(time.Now().Add(4 * time.Second))
	if err = socket.WriteJSON(map[string]any{"type": "subscribe", "topics": []string{}}); err != nil {
		t.Fatal(err)
	}
	var ack struct {
		Type   string `json:"type"`
		BootID string `json:"boot_id"`
	}
	if err = socket.ReadJSON(&ack); err != nil || ack.Type != "subscribe_ack" || ack.BootID != processBootID {
		t.Fatal("actual authenticated event protocol ack", ack, err)
	}
	// Do NOT close the client before cancellation/join. A network.Close waiting
	// for a WS handler before its application parent is canceled deadlocks here.
	cancel()
	select {
	case err = <-done:
		if err != nil {
			t.Fatal("actual Server TLS shutdown", err)
		}
	case <-time.After(8 * time.Second):
		_ = socket.Close() // emergency fixture rescue only AFTER the failed predicate
		select {
		case <-done:
		case <-time.After(8 * time.Second):
			t.Error("failed TLS shutdown did not settle after client rescue")
		}
		t.Fatal("Server failed to join with authenticated TLS events socket still open")
	}
	if !networkOwner.ShutdownComplete() {
		t.Fatal("Run returned before optional network owner joined")
	}
	if _, live := server.LivePort(); live {
		t.Fatal("Server advertised live TLS after Run completion")
	}
	// Pending real frames may precede close. A local timeout is NOT evidence that
	// the server closed its hijacked socket: require a non-timeout terminal read.
	_ = socket.SetReadDeadline(time.Now().Add(time.Second))
	for {
		_, _, readErr = socket.ReadMessage()
		if readErr == nil {
			continue
		}
		var timeout net.Error
		if errors.As(readErr, &timeout) && timeout.Timeout() {
			t.Fatal("TLS WebSocket survived Run completion", readErr)
		}
		break
	}
	if err = networkOwner.store.Reader.PingContext(context.Background()); err == nil {
		t.Fatal("actual borrowed Reader remained open after Server.Run")
	}
	if err = networkOwner.store.Writer.PingContext(context.Background()); err == nil {
		t.Fatal("actual borrowed Writer remained open after Server.Run")
	}
	for _, endpoint := range []string{address, server.Address()} {
		conn, dialErr := net.DialTimeout("tcp", endpoint, 200*time.Millisecond)
		if dialErr == nil {
			conn.Close()
			t.Fatal("actual listener survived owned shutdown", endpoint)
		}
	}
	lock, err := acquireProfile(cfg.DataDir)
	if err != nil {
		t.Fatal("profile lock survived complete Server teardown", err)
	}
	if err = lock.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := state.Open(context.Background(), cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	var count int
	if err = reopened.Reader.QueryRow(`SELECT count(*) FROM users WHERE id=?`, root.ID).Scan(&count); err != nil || count != 1 {
		t.Fatal("private state did not survive shutdown/reopen", count, err)
	}
}
