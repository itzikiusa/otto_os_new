package clickhouse

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"sync"

	"otto/internal/dbdrivers/model"
)

// nativeCLITransportCheck has no network or filesystem side effects. Listing
// formats and preparation share the same connection eligibility decision.
func nativeCLITransportCheck(cfg model.Config) error {
	if err := cfg.Check(); err != nil {
		return err
	}
	if transportFor(cfg) != transportNative {
		return errors.New("native client requires an explicitly selected native connection")
	}
	if cfg.TLS.Enabled() || cfg.Port%10000 == 9440 {
		if _, err := tlsConfigFor(cfg, true); err != nil {
			return err
		}
	}
	return nil
}

type nativeCLITransportSecurity struct {
	cfg model.Config
	// The injected boundary is private to pure tests. Production always uses
	// nativeConnect/configureNative and closes that exact preflight connection.
	mode       func(context.Context, model.Config) (int, error)
	bridge     nativeCLISecurityBridge
	openBridge func(context.Context, model.Config) (nativeCLISecurityBridge, error)
}

func cloneNativeCLIConfig(cfg model.Config) model.Config {
	clone := func(p *string) *string {
		if p == nil {
			return nil
		}
		s := *p
		return &s
	}
	cfg.User, cfg.Password, cfg.Database = clone(cfg.User), clone(cfg.Password), clone(cfg.Database)
	cfg.TLS.CACert, cfg.TLS.ClientCert, cfg.TLS.ClientKey, cfg.TLS.ServerName = clone(cfg.TLS.CACert), clone(cfg.TLS.ClientCert), clone(cfg.TLS.ClientKey), clone(cfg.TLS.ServerName)
	params := make(map[string]json.RawMessage, len(cfg.Params))
	for k, v := range cfg.Params {
		params[k] = append(json.RawMessage(nil), v...)
	}
	cfg.Params = params
	return cfg
}

func nativeCLITimezone(cfg model.Config) string {
	timezone := stringValue(cfg.ParamString("timezone"))
	if timezone == "" {
		return "UTC"
	}
	return timezone
}

func prepareNativeCLITransport(cfg model.Config) (*nativeCLITransportSecurity, error) {
	if err := nativeCLITransportCheck(cfg); err != nil {
		return nil, err
	}
	return &nativeCLITransportSecurity{cfg: cloneNativeCLIConfig(cfg), mode: nativeCLIReadOnlyMode, openBridge: openNativeCLITLSBridge}, nil
}

// writeConfig writes only service-owned controls. TLS is handled by the exact
// Go native TLS configuration, not by a second platform's trust implementation.
// CLI is started only after beforeStart has replaced its endpoint with the
// retained loopback relay. Non-TLS configurations retain their direct endpoint.
func (s *nativeCLITransportSecurity) writeConfig(field func(string, string) error) error {
	if err := field("secure", "false"); err != nil {
		return err
	}
	if err := field("no-secure", "true"); err != nil {
		return err
	}
	return field("session_timezone", nativeCLITimezone(s.cfg))
}

func nativeCLIReplaceField(content []byte, key, value string) ([]byte, error) {
	start, end := []byte("<"+key+">"), []byte("</"+key+">")
	at := bytes.Index(content, start)
	if at < 0 || bytes.Count(content, start) != 1 {
		return nil, errors.New("native client private field is missing or duplicated")
	}
	stop := bytes.Index(content[at+len(start):], end)
	if stop < 0 {
		return nil, errors.New("native client private field is incomplete")
	}
	stop += at + len(start)
	out := append([]byte(nil), content[:at+len(start)]...)
	out = append(out, []byte(value)...)
	return append(out, content[stop:]...), nil
}

// beforeStart runs within original Start admission and its lifecycle context.
// The exact effective readonly mode is sent with every CLI query, so neither a
// different connection/profile nor a client reconnect can remove its barrier.
func (s *nativeCLITransportSecurity) beforeStart(ctx context.Context, configPath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	mode := 0
	if boolParam(s.cfg, "__read_only_execution") {
		var err error
		mode, err = s.mode(ctx, s.cfg)
		if err != nil {
			return err
		}
		if mode != 1 && mode != 2 {
			return errors.New("native client readonly setup returned an unprotected mode")
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	content, err := os.ReadFile(configPath)
	if err != nil {
		return err
	}
	const end = "</config>"
	if !bytes.HasSuffix(content, []byte(end)) {
		return errors.New("native client private config is incomplete")
	}
	if s.cfg.TLS.Enabled() || s.cfg.Port%10000 == 9440 {
		bridge, err := s.openBridge(ctx, s.cfg)
		if err != nil {
			return err
		}
		s.bridge = bridge
		host, port, err := net.SplitHostPort(bridge.Address())
		if err != nil || host != "127.0.0.1" {
			return errors.New("native client TLS relay requires its owned loopback endpoint")
		}
		content, err = nativeCLIReplaceField(content, "host", host)
		if err != nil {
			return err
		}
		content, err = nativeCLIReplaceField(content, "port", port)
		if err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if mode != 0 {
		setting := []byte("<readonly>" + strconv.Itoa(mode) + "</readonly></config>")
		content = append(content[:len(content)-len(end)], setting...)
	}
	return os.WriteFile(configPath, content, 0600)
}

func (s *nativeCLITransportSecurity) Close(ctx context.Context) error {
	if s == nil || s.bridge == nil {
		return nil
	}
	return s.bridge.Close(ctx)
}

// One original outbound TLS socket is retained for one CLI connection. The
// listener is never public, and no HTTP or plaintext remote fallback exists.
type nativeCLISecurityBridge interface {
	Address() string
	Close(context.Context) error
}
type nativeCLITLSBridge struct {
	listener net.Listener
	upstream net.Conn
	mu       sync.Mutex
	local    net.Conn
	stopOnce sync.Once
	done     chan struct{}
}

func (b *nativeCLITLSBridge) Address() string { return b.listener.Addr().String() }
func (b *nativeCLITLSBridge) stop() {
	b.stopOnce.Do(func() {
		_ = b.listener.Close()
		_ = b.upstream.Close()
		b.mu.Lock()
		local := b.local
		b.mu.Unlock()
		if local != nil {
			_ = local.Close()
		}
	})
}
func (b *nativeCLITLSBridge) Close(ctx context.Context) error {
	if ctx == nil {
		return errors.New("native TLS bridge close context required")
	}
	b.stop()
	select {
	case <-b.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func openNativeCLITLSBridge(ctx context.Context, cfg model.Config) (nativeCLISecurityBridge, error) {
	tlsConfig, err := tlsConfigFor(cfg, true)
	if err != nil {
		return nil, err
	}
	// These are the same native driver dialer/TLS rules, including tunnel host,
	// explicit ServerName, macOS roots and custom CA; client certs remain subject
	// to the existing tlsConfigFor behavior rather than a new policy here.
	dialer := tls.Dialer{NetDialer: &net.Dialer{}, Config: tlsConfig}
	upstream, err := dialer.DialContext(ctx, "tcp", hostPort(cfg.Host, cfg.Port))
	if err != nil {
		return nil, err
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		_ = upstream.Close()
		return nil, err
	}
	b := &nativeCLITLSBridge{listener: listener, upstream: upstream, done: make(chan struct{})}
	go b.serve(ctx)
	return b, nil
}

// A stopped registration cannot run; an already scheduled callback must finish
// before the bridge publishes its original worker join. sync.Once only joins a
// stop body already entered, not a callback scheduled after that body returned.
func nativeCLICancelCallback(ctx context.Context, callback func()) func() {
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { defer close(done); callback() })
	return func() {
		if !stop() {
			<-done
		}
	}
}

func (b *nativeCLITLSBridge) serve(ctx context.Context) {
	joinCallback := nativeCLICancelCallback(ctx, b.stop)
	defer close(b.done)
	defer joinCallback()
	defer b.stop()
	local, err := b.listener.Accept()
	if err != nil {
		return
	}
	// Exactly one admitted connection can reach the retained remote TLS socket.
	_ = b.listener.Close()
	b.mu.Lock()
	b.local = local
	b.mu.Unlock()
	if ctx.Err() != nil {
		_ = local.Close()
		return
	}
	copied := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(b.upstream, local); copied <- struct{}{} }()
	go func() { _, _ = io.Copy(local, b.upstream); copied <- struct{}{} }()
	<-copied
	_ = local.Close()
	_ = b.upstream.Close()
	<-copied
}

func nativeCLIReadOnlyMode(ctx context.Context, cfg model.Config) (int, error) {
	client, err := nativeConnect(ctx, cfg)
	if err != nil {
		return 0, err
	}
	defer client.Close()
	rows, err := nativeQuery(ctx, client, "SELECT toUInt8(getSetting('readonly')) AS mode, timezone() AS timezone", nil)
	if err != nil {
		return 0, err
	}
	if len(rows.Data) != 1 || len(rows.Data[0]) != 2 {
		return 0, errors.New("native client readonly probe returned no mode/timezone")
	}
	mode := nativeMode(rows.Data[0][0])
	if mode != 1 && mode != 2 || rows.Data[0][1] != nativeCLITimezone(cfg) {
		return 0, fmt.Errorf("native client readonly/timezone setup is not protected")
	}
	return mode, nil
}

// Keep raw query text and scalar format values opaque to this transport layer.
// No query rewrite, multiquery wrapper, SQL fallback or HTTP path is introduced.
