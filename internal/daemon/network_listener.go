package daemon

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"os"
	"otto/internal/config"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/transcript"
	"sync"
	"time"
)

// networkListener owns the optional additional IPv4 TLS lane. It borrows the
// actual Store and shared handler; Close must join before either is torn down.
// Construction is inert. Source has no IPv6 LAN lane: ::1 is a separate HTTP
// alias of the primary loopback listener, not an opt-in network listener.
type networkListener struct {
	cfg      config.Config
	store    *state.Store
	handler  http.Handler
	logger   *slog.Logger
	listen   func(context.Context, string, string) (net.Listener, error)
	drainCap time.Duration

	mu                    sync.Mutex
	started, closed, live bool
	port                  uint16
	address               string
	cancel                context.CancelFunc
	startDone, done       chan struct{}
	closeErr              error
	admission             sync.Mutex
	admissionClosed       bool
	requests              sync.WaitGroup
}

func newNetworkListener(cfg config.Config, store *state.Store, handler http.Handler, logger *slog.Logger) *networkListener {
	if logger == nil {
		logger = slog.Default()
	}
	return &networkListener{cfg: cfg, store: store, handler: handler, logger: logger,
		listen: (&net.ListenConfig{}).Listen, drainCap: httpDrainCap,
		startDone: make(chan struct{}), done: make(chan struct{})}
}

func (r *networkListener) Start(parent context.Context) error {
	if parent == nil {
		return errors.New("network listener startup requires context")
	}
	r.mu.Lock()
	if r.started || r.closed {
		r.mu.Unlock()
		return errors.New("network listener owner can only start once")
	}
	r.started = true
	ctx, cancel := context.WithCancel(parent)
	r.cancel = cancel
	r.mu.Unlock()
	defer close(r.startDone)
	inactive := func() { cancel(); close(r.done) }
	if err := ctx.Err(); err != nil {
		inactive()
		return err
	}
	if r.store == nil || r.handler == nil {
		inactive()
		return errors.New("network listener requires actual Store and handler")
	}
	raw, err := settings.New(r.store).Get(ctx, config.NetworkListenerSettingKey)
	if err != nil {
		inactive()
		return fmt.Errorf("read network_listener setting: %w", err)
	}
	desired, err := config.NetworkListenerFromSetting(raw, r.cfg.Port)
	if err != nil {
		inactive()
		return fmt.Errorf("read network_listener setting: %w", err)
	}
	if !desired.Enabled {
		inactive()
		return nil
	}
	tlsConfig, err := r.loadTLS()
	if err != nil {
		r.logger.Error("network listener TLS setup failed", "error", err)
		inactive()
		return nil // Source skips only the optional lane on TLS failure.
	}
	listener, err := r.listen(ctx, "tcp4", desired.Address())
	if err != nil {
		r.logger.Error("network listener: bind failed", "address", desired.Address(), "error", err)
		inactive()
		return nil
	}
	if err = ctx.Err(); err != nil {
		_ = listener.Close()
		inactive()
		return err
	}
	server := &http.Server{Handler: http.HandlerFunc(r.serveHTTP), BaseContext: func(net.Listener) context.Context { return ctx }, TLSConfig: tlsConfig, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second}
	served := make(chan error, 1)
	r.mu.Lock()
	if r.closed || ctx.Err() != nil {
		r.mu.Unlock()
		_ = listener.Close()
		inactive()
		return context.Canceled
	}
	r.live, r.port, r.address = true, desired.Port, listener.Addr().String()
	// ServeTLS installs Go's actual HTTP/2 support and ALPN, matching source
	// axum-server0.8's h2/http1.1 advertisement. Certificates are already loaded;
	// empty filenames do not generate, reread or replace material here.
	go func() { served <- server.ServeTLS(listener, "", "") }()
	go r.join(ctx, server, served)
	r.mu.Unlock()
	r.logger.Info("network listener on HTTPS", "address", desired.Address(), "TLS", true)
	return nil
}

func (r *networkListener) serveHTTP(w http.ResponseWriter, q *http.Request) {
	r.admission.Lock()
	if r.admissionClosed {
		r.admission.Unlock()
		http.Error(w, "server shutting down", http.StatusServiceUnavailable)
		return
	}
	r.requests.Add(1)
	r.admission.Unlock()
	defer r.requests.Done()
	r.handler.ServeHTTP(w, q)
}

func (r *networkListener) join(ctx context.Context, server *http.Server, served <-chan error) {
	var serveErr error
	received := false
	select {
	case serveErr = <-served:
		received = true
	case <-ctx.Done():
	}
	// A serving failure must cancel hijacked requests too. Shutdown does not
	// close WebSockets, and their leases must finish before this owner joins.
	r.cancel()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), r.drainCap)
	shutdownErr := server.Shutdown(shutdownCtx)
	cancel()
	if shutdownErr != nil {
		shutdownErr = errors.Join(shutdownErr, server.Close())
	}
	if !received {
		serveErr = <-served
	}
	if errors.Is(serveErr, http.ErrServerClosed) {
		serveErr = nil
	}
	// Fence admission before waiting: even a connection goroutine already queued
	// at shutdown cannot add a handler lease after a zero WaitGroup observation.
	r.admission.Lock()
	r.admissionClosed = true
	r.admission.Unlock()
	r.mu.Lock()
	r.live = false
	r.mu.Unlock()
	r.requests.Wait()
	if serveErr != nil {
		r.logger.Error("network listener", "error", serveErr)
	}
	r.mu.Lock()
	r.closeErr = errors.Join(shutdownErr, serveErr)
	r.cancel()
	r.mu.Unlock()
	close(r.done)
}

// LivePort is actual serving state, separate from saved desired settings. Source
// records the configured value even for port zero; Address exposes the actual
// bound endpoint to trusted host code without changing that source behavior.
func (r *networkListener) LivePort() (uint16, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.port, r.live
}
func (r *networkListener) Address() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.address
}
func (r *networkListener) ShutdownComplete() bool {
	select {
	case <-r.done:
		return true
	default:
		return false
	}
}

// Close cancels and joins owned serving/request work, never its borrowed Store.
// A deadline leaves the owner retained: callers must not close Store/handler
// dependencies until ShutdownComplete, even if a handler ignored cancellation.
func (r *networkListener) Close(ctx context.Context) error {
	if r == nil {
		return nil
	}
	if ctx == nil {
		return errors.New("network listener cleanup requires context")
	}
	r.mu.Lock()
	if !r.closed {
		r.closed = true
		if !r.started {
			close(r.startDone)
			close(r.done)
		}
		if r.cancel != nil {
			r.cancel()
		}
	}
	r.mu.Unlock()
	select {
	case <-r.startDone:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-r.done:
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.closeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *networkListener) loadTLS() (*tls.Config, error) {
	files := r.cfg.NetworkTLSFiles()
	_, certErr := os.Stat(files.CertPath)
	_, keyErr := os.Stat(files.KeyPath)
	if files.NeedsGeneration(certErr == nil, keyErr == nil) {
		// PathBuf::join/parent retain symlink/.. for OS resolution. Cleaning
		// either the file path or this mkdir parent can select another profile.
		tlsDir := *transcript.ParentPath(files.CertPath)
		if err := os.MkdirAll(tlsDir, 0777); err != nil {
			return nil, fmt.Errorf("create %s: %w", tlsDir, err)
		}
		certPEM, keyPEM, der, err := generateNetworkCertificate()
		if err != nil {
			return nil, fmt.Errorf("generate self-signed cert: %w", err)
		}
		if err = os.WriteFile(files.CertPath, certPEM, 0666); err != nil {
			return nil, fmt.Errorf("write %s: %w", files.CertPath, err)
		}
		if err = os.WriteFile(files.KeyPath, keyPEM, 0666); err != nil {
			return nil, fmt.Errorf("write %s: %w", files.KeyPath, err)
		}
		_ = os.Chmod(files.KeyPath, files.KeyMode) // Source best-effort Unix chmod.
		r.logger.Info("network TLS: generated self-signed cert", "path", files.CertPath, "fingerprint", config.CertificateFingerprint(der))
	} else if raw, err := os.ReadFile(files.CertPath); err == nil {
		if fingerprint, ok := config.PEMCertificateFingerprint(raw); ok {
			r.logger.Info("network TLS: using cert", "path", files.CertPath, "fingerprint", fingerprint)
		}
	}
	certRaw, err := os.ReadFile(files.CertPath)
	if err != nil {
		return nil, fmt.Errorf("load TLS cert/key: %w", err)
	}
	keyRaw, err := os.ReadFile(files.KeyPath)
	if err != nil {
		return nil, fmt.Errorf("load TLS cert/key: %w", err)
	}
	certPEM, keyPEM, err := networkPEMMaterial(certRaw, keyRaw)
	if err != nil {
		return nil, fmt.Errorf("load TLS cert/key: %w", err)
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, fmt.Errorf("load TLS cert/key: %w", err)
	}
	if !networkRingSignerCompatible(cert.PrivateKey) {
		return nil, errors.New("load TLS cert/key: failed to parse private key as RSA, ECDSA, or EdDSA")
	}
	return &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}, nil
}

// Source ottod explicitly installs rustls0.23.46's Ring provider. Preserve its
// imported signer set instead of silently accepting Go's P521 or small RSA
// keys. Ring0.17.14 rsa.rs/keypair.rs/public_exponent.rs fix these bounds; this
// checks that source policy after Go has parsed/validated the material, without
// claiming all DER parser corner cases of both libraries are interchangeable.
func networkRingSignerCompatible(key any) bool {
	switch k := key.(type) {
	case *ecdsa.PrivateKey:
		return k.Curve == elliptic.P256() || k.Curve == elliptic.P384()
	case *rsa.PrivateKey:
		return k.N != nil && k.N.BitLen() >= 2048 && k.N.BitLen() <= 4096 && k.E >= 65537 && uint64(k.E) <= (uint64(1)<<33)-1 && k.E&1 == 1
	case ed25519.PrivateKey:
		return true // Source accepts PKCS8 Ed25519 through any_eddsa_type.
	default:
		return false
	}
}

// networkPEMMaterial preserves axum-server0.8's asymmetric collection rules:
// certificates collect every iterator error; keys scan the whole file, reject
// a second decoded key, but retain one good key over recoverable PEM errors.
func networkPEMMaterial(certRaw, keyRaw []byte) ([]byte, []byte, error) {
	var certPEM, keyPEM []byte
	certs := networkPEMReader{raw: certRaw}
	for {
		block, err := certs.next()
		if err != nil {
			return nil, nil, errors.New("failed to parse certificate")
		}
		if block == nil {
			break
		}
		if block.Type == "CERTIFICATE" {
			certPEM = append(certPEM, pem.EncodeToMemory(block)...)
		}
	}
	keys := networkPEMReader{raw: keyRaw}
	keyErr := errors.New("The private key file contained no keys")
	for {
		block, err := keys.next()
		if block == nil && err == nil {
			break
		}
		if err != nil {
			if keyPEM == nil {
				keyErr = errors.New("failed to parse PEM")
			}
			continue
		}
		if block.Type != "RSA PRIVATE KEY" && block.Type != "PRIVATE KEY" && block.Type != "EC PRIVATE KEY" {
			continue
		}
		if keyPEM != nil {
			return nil, nil, errors.New("The private key file containsed multiple keys (it must only contain one)")
		}
		keyPEM, keyErr = pem.EncodeToMemory(block), nil
	}
	return certPEM, keyPEM, keyErr
}

// networkPEMReader mirrors rustls-pki-types1.15.1's SliceIter read_section/read
// boundary instead of pem.Decode, which silently skips malformed known blocks.
// Its state after a failed item permits the source's next-item key recovery.
type networkPEMReader struct{ raw []byte }

func (p *networkPEMReader) next() (*pem.Block, error) {
	var label []byte
	var encoded []byte
	for len(p.raw) > 0 {
		end := bytes.IndexAny(p.raw, "\r\n")
		var line []byte
		if end < 0 {
			line, p.raw = p.raw, nil
		} else {
			line, p.raw = p.raw[:end], p.raw[end+1:]
		}
		if bytes.HasPrefix(line, []byte("-----BEGIN ")) {
			trailer, pos := 0, len(line)
			for i := len(line) - 1; i >= 0; i-- {
				if line[i] == '-' {
					trailer++
					pos = i
				} else if line[i] != ' ' && line[i] != '\r' && line[i] != '\n' {
					break
				}
			}
			if trailer != 5 {
				return nil, errors.New("illegal PEM section start")
			}
			label = line[11:pos]
			continue
		}
		if label == nil {
			continue
		}
		marker := append(append([]byte("-----END "), label...), []byte("-----")...)
		if bytes.HasPrefix(line, marker) {
			if !knownNetworkPEMLabel(string(label)) {
				label, encoded = nil, nil
				continue
			}
			// Source accepts ASCII whitespace, optional whole padding and
			// noncanonical trailing bits; it rejects incomplete padding.
			compact := make([]byte, 0, len(encoded))
			for _, b := range encoded {
				if b != ' ' && (b < '\t' || b > '\r') {
					compact = append(compact, b)
				}
			}
			decoder := base64.RawStdEncoding
			if bytes.ContainsRune(compact, '=') {
				decoder = base64.StdEncoding
			}
			der, err := decoder.DecodeString(string(compact))
			if err != nil {
				return nil, errors.New("invalid PEM base64")
			}
			return &pem.Block{Type: string(label), Bytes: der}, nil
		}
		encoded = append(encoded, line...)
		if len(encoded) > 256*1024*1024 {
			return nil, errors.New("PEM section too large")
		}
	}
	if label != nil {
		return nil, errors.New("missing PEM section end")
	}
	return nil, nil
}

func knownNetworkPEMLabel(label string) bool {
	switch label {
	case "CERTIFICATE", "PUBLIC KEY", "RSA PRIVATE KEY", "PRIVATE KEY", "EC PRIVATE KEY", "X509 CRL", "CERTIFICATE REQUEST", "ECHCONFIG":
		return true
	default:
		return false
	}
}

// Rcgen0.14.10's generate_simple_self_signed defaults are P256/SHA256, PKCS8,
// CN rcgen self signed cert, 1975→4096, NoCa and no key/EKU constraints. Its
// automatic serial is the first20 SHA256 bytes of the raw public key, MSB clear.
func generateNetworkCertificate() ([]byte, []byte, []byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, nil, err
	}
	digest := sha256.Sum256(elliptic.Marshal(key.Curve, key.X, key.Y))
	digest[0] &= 0x7f
	template := &x509.Certificate{SerialNumber: new(big.Int).SetBytes(digest[:20]),
		Subject:   pkix.Name{CommonName: "rcgen self signed cert"},
		NotBefore: time.Date(1975, 1, 1, 0, 0, 0, 0, time.UTC), NotAfter: time.Date(4096, 1, 1, 0, 0, 0, 0, time.UTC),
		DNSNames: []string{"localhost", "otto.local"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, SignatureAlgorithm: x509.ECDSAWithSHA256}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, nil, nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), der, nil
}
