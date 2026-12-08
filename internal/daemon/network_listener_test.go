package daemon

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"os"
	"otto/internal/config"
	"otto/internal/settings"
	"otto/internal/state"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func networkFixture(t *testing.T, value string, handler http.Handler) (*networkListener, *state.Store, *bytes.Buffer) {
	t.Helper()
	dir := t.TempDir()
	s, err := featureFixtureStore(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if value != "" {
		if err = settings.New(s).Put(context.Background(), config.NetworkListenerSettingKey, json.RawMessage(value)); err != nil {
			t.Fatal(err)
		}
	}
	var logs bytes.Buffer
	r := newNetworkListener(config.Config{DataDir: filepath.Join(dir, "material"), Port: 0}, s, handler, slog.New(slog.NewTextHandler(&logs, nil)))
	r.listen = func(ctx context.Context, network, address string) (net.Listener, error) {
		if network != "tcp4" || address != "0.0.0.0:0" {
			t.Errorf("source lane %s %s", network, address)
		}
		return (&net.ListenConfig{}).Listen(ctx, "tcp4", "127.0.0.1:0")
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := r.Close(ctx); err != nil && !r.ShutdownComplete() {
			t.Error(err)
		}
	})
	return r, s, &logs
}

func TestNetworkListenerDisabledAndUntouchedCloseHaveNoMaterialOrBind(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"", `{"enabled":false}`, `{"enabled":"true"}`} {
		r, s, _ := networkFixture(t, raw, http.NotFoundHandler())
		r.listen = func(context.Context, string, string) (net.Listener, error) {
			t.Fatal("disabled bound socket")
			return nil, nil
		}
		if err := r.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, live := r.LivePort(); live || !r.ShutdownComplete() {
			t.Fatal("disabled lane advertised or owns worker")
		}
		if _, err := os.Stat(r.cfg.DataDir); !os.IsNotExist(err) {
			t.Fatal("disabled material I/O", err)
		}
		if _, err := settings.New(s).Get(context.Background(), "anything"); err != nil {
			t.Fatal("borrowed Store closed", err)
		}
	}
	r, s, _ := networkFixture(t, "", http.NotFoundHandler())
	if err := r.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := r.Start(context.Background()); err == nil {
		t.Fatal("closed owner started")
	}
	if _, err := settings.New(s).Get(context.Background(), "anything"); err != nil {
		t.Fatal(err)
	}
}

func TestNetworkListenerSettingsFailurePreservesFatalSourceError(t *testing.T) {
	t.Parallel()
	r, s, _ := networkFixture(t, "", http.NotFoundHandler())
	if _, err := s.Writer.Exec(`INSERT INTO settings(key,value_json) VALUES('network_listener','{')`); err != nil {
		t.Fatal(err)
	}
	if err := r.Start(context.Background()); err == nil || !strings.Contains(err.Error(), "read network_listener setting:") {
		t.Fatal(err)
	}
	if _, err := os.Stat(r.cfg.DataDir); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if !r.ShutdownComplete() {
		t.Fatal("failed read left owner live")
	}
}

func TestNetworkListenerRealTLSSharedHandlerAndGeneratedIdentity(t *testing.T) {
	t.Parallel()
	peer := make(chan string, 1)
	r, s, logs := networkFixture(t, `{"enabled":true,"port":0}`, http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		peer <- q.RemoteAddr
		w.Header().Set("X-Shared", "yes")
		_, _ = io.WriteString(w, "actual shared handler")
	}))
	if err := r.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if port, live := r.LivePort(); !live || port != 0 {
		t.Fatal("source records configured port, not fictitious allocated value", port, live)
	}
	files := r.cfg.NetworkTLSFiles()
	certRaw, err := os.ReadFile(files.CertPath)
	if err != nil {
		t.Fatal(err)
	}
	keyRaw, err := os.ReadFile(files.KeyPath)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(certRaw)
	if block == nil {
		t.Fatal("no cert")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cert.DNSNames, []string{"localhost", "otto.local"}) || len(cert.IPAddresses) != 1 || !cert.IPAddresses[0].Equal(net.ParseIP("127.0.0.1")) {
		t.Fatal(cert.DNSNames, cert.IPAddresses)
	}
	if cert.Subject.CommonName != "rcgen self signed cert" || !bytes.Equal(cert.RawSubject, cert.RawIssuer) || cert.IsCA || cert.KeyUsage != 0 || len(cert.ExtKeyUsage) != 0 || cert.NotBefore != time.Date(1975, 1, 1, 0, 0, 0, 0, time.UTC) || cert.NotAfter != time.Date(4096, 1, 1, 0, 0, 0, 0, time.UTC) {
		t.Fatal("source rcgen identity diverged", cert.Subject, cert.NotBefore, cert.NotAfter)
	}
	pub, ok := cert.PublicKey.(*ecdsa.PublicKey)
	if !ok || pub.Curve != elliptic.P256() || cert.SignatureAlgorithm != x509.ECDSAWithSHA256 {
		t.Fatal("wrong source default key/signature")
	}
	digest := sha256.Sum256(elliptic.Marshal(pub.Curve, pub.X, pub.Y))
	digest[0] &= 0x7f
	if cert.SerialNumber.Cmp(new(big.Int).SetBytes(digest[:20])) != 0 {
		t.Fatal("serial not source public-key digest")
	}
	if err = cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature); err != nil {
		t.Fatal(err)
	}
	keyBlock, _ := pem.Decode(keyRaw)
	if keyBlock == nil || keyBlock.Type != "PRIVATE KEY" {
		t.Fatal("source key is PKCS8")
	}
	if _, err = x509.ParsePKCS8PrivateKey(keyBlock.Bytes); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(files.KeyPath)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}, ForceAttemptHTTP2: true}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 3 * time.Second}
	resp, err := client.Get("https://" + r.Address() + "/same")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "actual shared handler" || resp.Header.Get("X-Shared") != "yes" || resp.TLS == nil {
		t.Fatal(resp.Status, string(body))
	}
	if resp.ProtoMajor != 2 || resp.TLS.NegotiatedProtocol != "h2" {
		t.Fatal("source axum-server0.8 offers h2 before http/1.1", resp.Proto, resp.TLS.NegotiatedProtocol)
	}
	if address := <-peer; !strings.HasPrefix(address, "127.0.0.1:") {
		t.Fatal("lost actual socket peer", address)
	}
	if !strings.Contains(logs.String(), config.CertificateFingerprint(cert.Raw)) {
		t.Fatal("missing generated fingerprint")
	}
	// Saved changes do not hot-rebind this source boot-time lane.
	if err = settings.New(s).Put(context.Background(), config.NetworkListenerSettingKey, json.RawMessage(`{"enabled":false}`)); err != nil {
		t.Fatal(err)
	}
	if _, live := r.LivePort(); !live {
		t.Fatal("setting save claimed to stop actual lane")
	}
	address := r.Address()
	if err = r.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, live := r.LivePort(); live || !r.ShutdownComplete() {
		t.Fatal("close did not revoke/join")
	}
	if conn, err := net.DialTimeout("tcp", address, 100*time.Millisecond); err == nil {
		conn.Close()
		t.Fatal("closed listener accepted")
	}
	if _, err = settings.New(s).Get(context.Background(), "anything"); err != nil {
		t.Fatal("listener closed borrowed Store", err)
	}
	// Complete existing pair is reused byte-for-byte.
	r2 := newNetworkListener(r.cfg, s, http.NotFoundHandler(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if _, err = r2.loadTLS(); err != nil {
		t.Fatal(err)
	}
	a, _ := os.ReadFile(files.CertPath)
	b, _ := os.ReadFile(files.KeyPath)
	if !bytes.Equal(a, certRaw) || !bytes.Equal(b, keyRaw) {
		t.Fatal("existing identity replaced")
	}
	// Missing either member regenerates both, as source does.
	if err = os.Remove(files.KeyPath); err != nil {
		t.Fatal(err)
	}
	if _, err = r2.loadTLS(); err != nil {
		t.Fatal(err)
	}
	a, _ = os.ReadFile(files.CertPath)
	if bytes.Equal(a, certRaw) {
		t.Fatal("missing key did not replace source pair")
	}
}

func TestNetworkListenerBadExistingTLSAndBindAreOptionalLaneFailures(t *testing.T) {
	t.Parallel()
	r, _, logs := networkFixture(t, `{"enabled":true}`, http.NotFoundHandler())
	files := r.cfg.NetworkTLSFiles()
	if err := os.MkdirAll(filepath.Dir(files.CertPath), 0700); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{files.CertPath, files.KeyPath} {
		if err := os.WriteFile(file, []byte("invalid existing material"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	r.listen = func(context.Context, string, string) (net.Listener, error) {
		t.Fatal("TLS failure bound plaintext fallback")
		return nil, nil
	}
	if err := r.Start(context.Background()); err != nil {
		t.Fatal("optional TLS failure became fatal", err)
	}
	if _, live := r.LivePort(); live || !r.ShutdownComplete() {
		t.Fatal("bad TLS advertised live")
	}
	data, _ := os.ReadFile(files.CertPath)
	if string(data) != "invalid existing material" || !strings.Contains(logs.String(), "network listener TLS setup failed") {
		t.Fatal("existing bad pair overwritten or failure hidden")
	}
	r, _, logs = networkFixture(t, `{"enabled":true}`, http.NotFoundHandler())
	held, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	r.listen = func(ctx context.Context, _, _ string) (net.Listener, error) {
		return (&net.ListenConfig{}).Listen(ctx, "tcp4", held.Addr().String())
	}
	if err = r.Start(context.Background()); err != nil {
		t.Fatal("optional bind failure became fatal", err)
	}
	if _, live := r.LivePort(); live || !r.ShutdownComplete() || !strings.Contains(logs.String(), "network listener: bind") {
		t.Fatal("failed bind live or hidden")
	}
}

func TestNetworkListenerCloseDeadlineRetainsOwnerUntilHandlerReturns(t *testing.T) {
	t.Parallel()
	entered, release := make(chan struct{}), make(chan struct{})
	r, _, _ := networkFixture(t, `{"enabled":true}`, http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { close(entered); <-release }))
	r.drainCap = 10 * time.Millisecond
	if err := r.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}} // private fixture only, handshake trust covered above.
	done := make(chan struct{})
	go func() {
		defer close(done)
		resp, _ := (&http.Client{Transport: transport, Timeout: time.Second}).Get("https://" + r.Address())
		if resp != nil {
			resp.Body.Close()
		}
	}()
	<-entered
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := r.Close(ctx); err == nil || r.ShutdownComplete() {
		t.Fatal("blocked handler falsely joined", err)
	}
	close(release)
	ctx2, cancel2 := context.WithTimeout(context.Background(), time.Second)
	defer cancel2()
	// Drain-cap expiry remains an observable close error, but owner must join.
	_ = r.Close(ctx2)
	if !r.ShutdownComplete() {
		t.Fatal("released handler not joined")
	}
	<-done
	transport.CloseIdleConnections()
}

func TestNetworkListenerParentCancellationJoinsAndClearsLiveState(t *testing.T) {
	t.Parallel()
	r, _, _ := networkFixture(t, `{"enabled":true}`, http.NotFoundHandler())
	ctx, cancel := context.WithCancel(context.Background())
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	address := r.Address()
	cancel()
	select {
	case <-r.done:
	case <-time.After(time.Second):
		t.Fatal("shared parent shutdown did not join network lane")
	}
	if _, live := r.LivePort(); live || !r.ShutdownComplete() {
		t.Fatal("canceled lane still advertised")
	}
	if conn, err := net.DialTimeout("tcp4", address, 100*time.Millisecond); err == nil {
		conn.Close()
		t.Fatal("shared shutdown left listener accepting")
	}
}

func TestNetworkListenerSourceRingPreservesImportedEd25519(t *testing.T) {
	t.Parallel()
	r, _, _ := networkFixture(t, `{"enabled":true}`, http.NotFoundHandler())
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	certificate := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "private Ed25519 fixture"},
		NotBefore: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC), NotAfter: time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC), DNSNames: []string{"localhost"}}
	der, err := x509.CreateCertificate(rand.Reader, certificate, certificate, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	files := r.cfg.NetworkTLSFiles()
	if err := os.MkdirAll(filepath.Dir(files.CertPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(files.CertPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(files.KeyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := r.loadTLS()
	if err != nil {
		t.Fatal("source Ring accepts PKCS8 Ed25519", err)
	}
	if _, ok := loaded.Certificates[0].PrivateKey.(ed25519.PrivateKey); !ok {
		t.Fatal("actual imported key type changed")
	}
}
