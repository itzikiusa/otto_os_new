package clickhouse

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"otto/internal/dbconfig"
	"otto/internal/dbdrivers/model"
)

func transportSecurityConfig() model.Config {
	return model.FromConfig(dbconfig.ResolvedConfig{Engine: dbconfig.Clickhouse, Host: "db.example.test", Port: 9000})
}
func transportSecurityFields(t *testing.T, raw []byte) map[string]string {
	t.Helper()
	dec := xml.NewDecoder(strings.NewReader(string(raw)))
	fields := map[string]string{}
	var path []string
	for {
		token, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		switch v := token.(type) {
		case xml.StartElement:
			path = append(path, v.Name.Local)
		case xml.EndElement:
			path = path[:len(path)-1]
		case xml.CharData:
			fields[strings.Join(path, "/")] += string(v)
		}
	}
	return fields
}
func transportSecurityPlan(t *testing.T, cfg model.Config) *NativeCLIPlan {
	t.Helper()
	parent := t.TempDir()
	if err := os.Chmod(parent, 0700); err != nil {
		t.Fatal(err)
	}
	plan, err := PrepareNativeCLI(parent, "/never-executed", strings.Repeat("a", 64), cfg, "SELECT 1 FORMAT CSV", "transport-control", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := plan.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return plan
}
func TestNativeCLITLSTransportMatchesNativeSelectionAndNamePrecedence(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		port                       uint16
		mode                       model.TLSMode
		tunnel, override, wantName string
		verify                     bool
	}{
		{name: "explicit plain Cloud", port: 9000, mode: model.TLSDisabled},
		{name: "secure port", port: 9440, mode: model.TLSDisabled, wantName: "db.example.test", verify: true},
		{name: "required", port: 9000, mode: model.TLSRequired, wantName: "db.example.test", verify: true},
		{name: "preferred still secure", port: 9000, mode: model.TLSPreferred, wantName: "db.example.test", verify: true},
		{name: "tunnel", port: 9000, mode: model.TLSRequired, tunnel: "original.example.test", wantName: "original.example.test", verify: true},
		{name: "explicit name wins", port: 9000, mode: model.TLSRequired, tunnel: "original.example.test", override: "cert.example.test", wantName: "cert.example.test", verify: true},
		{name: "explicit noverify", port: 9000, mode: model.TLSRequired, wantName: "db.example.test", verify: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := transportSecurityConfig()
			cfg.Port = tc.port
			cfg.TLS.Mode = tc.mode
			cfg.TLS.Verify = tc.verify
			cfg.Params = map[string]json.RawMessage{}
			if tc.tunnel != "" {
				cfg.Params["__tunnel_host"], _ = json.Marshal(tc.tunnel)
			}
			if tc.override != "" {
				cfg.TLS.ServerName = &tc.override
			}
			plan := transportSecurityPlan(t, cfg)
			raw, err := os.ReadFile(filepath.Join(plan.directory, "client.xml"))
			if err != nil {
				t.Fatal(err)
			}
			fields := transportSecurityFields(t, raw)
			secure := tc.mode != model.TLSDisabled || tc.port%10000 == 9440
			if fields["config/secure"] != "false" || fields["config/no-secure"] != "true" || fields["config/session_timezone"] != "UTC" {
				t.Fatal(fields)
			}
			called := 0
			bridge := &transportSecurityFakeBridge{address: "127.0.0.1:34567"}
			plan.security.openBridge = func(ctx context.Context, got model.Config) (nativeCLISecurityBridge, error) {
				called++
				gotTLS, err := tlsConfigFor(got, true)
				if err != nil {
					t.Fatal(err)
				}
				if gotTLS.ServerName != tc.wantName || gotTLS.InsecureSkipVerify == tc.verify {
					t.Fatal("native TLS policy changed", gotTLS.ServerName)
				}
				if got.Host != cfg.Host || got.Port != cfg.Port {
					t.Fatal("remote address changed")
				}
				return bridge, nil
			}
			if err := plan.security.beforeStart(context.Background(), filepath.Join(plan.directory, "client.xml")); err != nil {
				t.Fatal(err)
			}
			final, err := os.ReadFile(filepath.Join(plan.directory, "client.xml"))
			if err != nil {
				t.Fatal(err)
			}
			fields = transportSecurityFields(t, final)
			if secure {
				if called != 1 || fields["config/host"] != "127.0.0.1" || fields["config/port"] != "34567" {
					t.Fatal(fields, called)
				}
			} else if called != 0 || fields["config/host"] != cfg.Host {
				t.Fatal(fields, called)
			}
			if query, err := os.ReadFile(filepath.Join(plan.directory, "query.sql")); err != nil || string(query) != "SELECT 1 FORMAT CSV" {
				t.Fatal("transport rewrote opaque query", err)
			}
		})
	}
}
func TestNativeCLITransportBadCAAndRetiredLifecycleRefuseBeforeAttempt(t *testing.T) {
	cfg := transportSecurityConfig()
	cfg.TLS.Mode = model.TLSRequired
	bad := "not PEM"
	cfg.TLS.CACert = &bad
	if err := nativeCLITransportCheck(cfg); err == nil {
		t.Fatal("native bad CA accepted")
	}
	cfg = transportSecurityConfig()
	cfg.Lifecycle = model.NewLifecycle()
	cfg.Lifecycle.Retire()
	if err := nativeCLITransportCheck(cfg); err == nil {
		t.Fatal("retired transport accepted")
	}
}
func TestNativeCLIManagedReadonlyCarriesExactProtectedModePerActualQuery(t *testing.T) {
	for _, mode := range []int{1, 2} {
		t.Run(string(rune('0'+mode)), func(t *testing.T) {
			cfg := transportSecurityConfig()
			cfg.Params = map[string]json.RawMessage{"__read_only_execution": json.RawMessage("true"), "timezone": json.RawMessage(`"Europe/Berlin"`)}
			plan := transportSecurityPlan(t, cfg)
			calls := 0
			plan.security.mode = func(ctx context.Context, got model.Config) (int, error) {
				calls++
				if !boolParam(got, "__read_only_execution") || nativeCLITimezone(got) != "Europe/Berlin" {
					t.Fatal("authority changed")
				}
				return mode, nil
			}
			path := filepath.Join(plan.directory, "client.xml")
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(before), "<readonly>") {
				t.Fatal("unproved mode selected")
			}
			if err := plan.security.beforeStart(context.Background(), path); err != nil {
				t.Fatal(err)
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			fields := transportSecurityFields(t, after)
			if calls != 1 || fields["config/readonly"] != string(rune('0'+mode)) || fields["config/session_timezone"] != "Europe/Berlin" {
				t.Fatal(fields, calls)
			}
			// Same mode is sent with each CLI query, including reconnects; mode1 is not
			// upgraded/downgraded to2, while mutable profiles retain mode2 restrictions.
		})
	}
}
func TestNativeCLIReadonlyErrorsCancellationAndUnprotectedModeNeverReachConfig(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mode   int
		err    error
		cancel bool
	}{{name: "unprotected", mode: 0}, {name: "invalid", mode: -1}, {name: "probe error", err: errors.New("probe failed")}, {name: "cancel", mode: 2, cancel: true}} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := transportSecurityConfig()
			cfg.Params = map[string]json.RawMessage{"__read_only_execution": json.RawMessage("true")}
			plan := transportSecurityPlan(t, cfg)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			plan.security.mode = func(context.Context, model.Config) (int, error) {
				if tc.cancel {
					cancel()
				}
				return tc.mode, tc.err
			}
			path := filepath.Join(plan.directory, "client.xml")
			before, _ := os.ReadFile(path)
			if err := plan.security.beforeStart(ctx, path); err == nil {
				t.Fatal("unprotected setup accepted")
			}
			after, _ := os.ReadFile(path)
			if string(after) != string(before) {
				t.Fatal("failed setup changed query security")
			}
		})
	}
}
func TestNativeCLITransportSnapshotsAuthorityAndPlainRequestsNeverProbe(t *testing.T) {
	cfg := transportSecurityConfig()
	zone := "UTC"
	cfg.Params = map[string]json.RawMessage{"timezone": json.RawMessage(`"UTC"`)}
	cfg.TLS.ServerName = &zone
	plan := transportSecurityPlan(t, cfg)
	zone = "changed"
	cfg.Params["timezone"][1] = 'X'
	if stringValue(plan.security.cfg.TLS.ServerName) != "UTC" || nativeCLITimezone(plan.security.cfg) != "UTC" {
		t.Fatal("borrowed mutable authority")
	}
	plan.security.mode = func(context.Context, model.Config) (int, error) {
		t.Fatal("plain request probed readonly")
		return 0, nil
	}
	if err := plan.security.beforeStart(context.Background(), filepath.Join(plan.directory, "client.xml")); err != nil {
		t.Fatal(err)
	}
}

type transportSecurityFakeBridge struct {
	address string
	closed  int
}

func (b *transportSecurityFakeBridge) Address() string             { return b.address }
func (b *transportSecurityFakeBridge) Close(context.Context) error { b.closed++; return nil }

type transportSecurityPipeListener struct {
	conn  net.Conn
	once  sync.Once
	ready chan struct{}
}

func (l *transportSecurityPipeListener) Accept() (net.Conn, error) {
	l.once.Do(func() { close(l.ready) })
	return l.conn, nil
}
func (l *transportSecurityPipeListener) Close() error   { return nil }
func (l *transportSecurityPipeListener) Addr() net.Addr { return transportSecurityPipeAddr{} }

type transportSecurityPipeAddr struct{}

func (transportSecurityPipeAddr) Network() string { return "pipe" }
func (transportSecurityPipeAddr) String() string  { return "127.0.0.1:12345" }
func TestNativeCLITLSRelayCancellationJoinsOriginalPipeWorkers(t *testing.T) {
	local, cli := net.Pipe()
	upstream, remote := net.Pipe()
	defer cli.Close()
	defer remote.Close()
	listener := &transportSecurityPipeListener{conn: local, ready: make(chan struct{})}
	bridge := &nativeCLITLSBridge{listener: listener, upstream: upstream, done: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go bridge.serve(ctx)
	<-listener.ready
	sent := make(chan error, 1)
	go func() { _, err := remote.Write([]byte("native")); sent <- err }()
	got := make([]byte, 6)
	if _, err := io.ReadFull(cli, got); err != nil || string(got) != "native" {
		t.Fatal(string(got), err)
	}
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	cancel()
	closeCtx, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	if err := bridge.Close(closeCtx); err != nil {
		t.Fatal("original relay did not join", err)
	}
	select {
	case <-bridge.done:
	default:
		t.Fatal("worker join not proved")
	}
	if err := bridge.Close(closeCtx); err != nil {
		t.Fatal("same bridge idempotent Close", err)
	}
}
func TestNativeCLITLSSetupFailureAndUnownedEndpointCannotReachCLI(t *testing.T) {
	cfg := transportSecurityConfig()
	cfg.TLS.Mode = model.TLSRequired
	for _, name := range []string{"TLS verification error", "unowned endpoint"} {
		t.Run(name, func(t *testing.T) {
			plan := transportSecurityPlan(t, cfg)
			path := filepath.Join(plan.directory, "client.xml")
			before, _ := os.ReadFile(path)
			sentinel := errors.New("synthetic certificate verification failure")
			plan.security.openBridge = func(context.Context, model.Config) (nativeCLISecurityBridge, error) {
				if name == "TLS verification error" {
					return nil, sentinel
				}
				return &transportSecurityFakeBridge{address: "192.0.2.1:9"}, nil
			}
			err := plan.security.beforeStart(context.Background(), path)
			if err == nil {
				t.Fatal("unsafe TLS setup accepted")
			}
			if name == "TLS verification error" && !errors.Is(err, sentinel) {
				t.Fatal("TLS root cause lost", err)
			}
			after, _ := os.ReadFile(path)
			if string(before) != string(after) {
				t.Fatal("failed TLS setup changed endpoint")
			}
		})
	}
}

func TestNativeCLICancelCallbackAlreadyScheduledMustJoinOriginalWorker(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		entered, release, returned := make(chan struct{}), make(chan struct{}), make(chan struct{})
		// The original cancellation callback stays held even though bridge stop may
		// already have finished; stop(false) alone cannot establish callback join.
		join := nativeCLICancelCallback(ctx, func() { close(entered); <-release })
		cancel()
		<-entered
		go func() { join(); close(returned) }()
		synctest.Wait()
		select {
		case <-returned:
			t.Fatal("scheduled original callback was not joined")
		default:
		}
		close(release)
		synctest.Wait()
		select {
		case <-returned:
		default:
			t.Fatal("original callback completion was not observed")
		}
		join()
	})
}
func TestNativeCLICancelCallbackStoppedRegistrationCannotRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		called := false
		join := nativeCLICancelCallback(ctx, func() { called = true })
		join()
		cancel()
		synctest.Wait()
		if called {
			t.Fatal("stopped registration executed after join")
		}
	})
}
