package memory

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Source remote.rs builds the raw endpoint string and passes it through
// reqwest's IntoUrl (url::Url::parse), then List's .query appends query pairs.
// It does not pass the raw string directly to Go net/url/net/http semantics.
func TestReviewRemoteMemorySourceURLConstruction(t *testing.T) {
	for _, tt := range []struct {
		name, base, want string
		list             bool
	}{
		{"leadingASCIIWhitespace", "  %s/prefix///", "/prefix/api/v1/workspaces/ws/memories/m", false},
		{"dotSegments", "%s/discard/../prefix", "/prefix/api/v1/workspaces/ws/memories/m", false},
		{"existingQueryAppend", "%s/proxy?carry=1", "/proxy?carry=1/api/v1/workspaces/ws/memories&collection=team", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			seen := make(chan string, 1)
			h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				seen <- r.URL.RequestURI()
				if tt.list {
					_ = json.NewEncoder(w).Encode([]Memory{})
				} else {
					_ = json.NewEncoder(w).Encode(remoteFixtureMemory("m"))
				}
			}))
			defer h.Close()
			base := fmt.Sprintf(tt.base, h.URL)
			c := NewRemoteClient(base, "private-review-token")
			defer c.Close()
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			var e error
			if tt.list {
				collection := "team"
				_, e = c.List(ctx, "ws", ListFilter{Collection: &collection})
			} else {
				_, e = c.Get(ctx, "ws", "m")
			}
			if e != nil {
				t.Fatalf("source-valid configured URL failed: %v", e)
			}
			select {
			case got := <-seen:
				if got != tt.want {
					t.Fatalf("request URI %q, want source %q", got, tt.want)
				}
			default:
				t.Fatal("no actual private HTTP request")
			}
		})
	}
}

// Cargo.lock pins reqwest 0.13.5; redirect.rs:239-249 additionally compares
// scheme before retaining bearer credentials. Both hops below are real owned
// HTTP peers. The fixture dialer maps the HTTPS hop to the private TLS peer
// while retaining the same logical authority/port in the redirect URL.
func TestReviewRemoteMemorySchemeRedirectStripsBearer(t *testing.T) {
	authorization := make(chan string, 1)
	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization <- r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(remoteFixtureMemory("m"))
	}))
	defer secure.Close()
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer private-review-capability" {
			t.Error("initial bearer not sent")
		}
		w.Header().Set("Location", "https://"+r.Host+"/redirected")
		w.WriteHeader(http.StatusFound)
	}))
	defer plain.Close()
	c := NewRemoteClient(plain.URL, "private-review-capability")
	defer c.Close()
	pool := x509.NewCertPool()
	pool.AddCert(secure.Certificate())
	transport := c.http.Transport.(*http.Transport)
	transport.DialTLSContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, e := (&net.Dialer{}).DialContext(ctx, "tcp", secure.Listener.Addr().String())
		if e != nil {
			return nil, e
		}
		host, _, _ := net.SplitHostPort(address)
		tlsConn := tls.Client(conn, &tls.Config{RootCAs: pool, ServerName: host})
		if e = tlsConn.HandshakeContext(ctx); e != nil {
			_ = conn.Close()
			return nil, e
		}
		return tlsConn, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, e := c.Get(ctx, "ws", "m"); e != nil {
		t.Fatal(e)
	}
	select {
	case got := <-authorization:
		if got != "" {
			t.Fatal("source strips bearer at scheme boundary; redirected peer received credential")
		}
	default:
		t.Fatal("redirect did not reach actual private TLS peer")
	}
}

// Rust Path::extension returns None for a dotfile with no other dot. Source
// vault.rs therefore ignores '.md'; Go filepath.Ext returns '.md' for it.
func TestReviewVaultReadDirIgnoresExtensionlessDotfile(t *testing.T) {
	dir := t.TempDir()
	if e := os.WriteFile(filepath.Join(dir, "a.md"), []byte("---\n---\nsource note"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(dir, ".md"), []byte{0xff}, 0600); e != nil {
		t.Fatal(e)
	}
	rows, e := ReadDirNotes(dir)
	if e != nil || len(rows) != 1 || rows[0].Body != "source note" {
		t.Fatalf("source ignores extensionless dotfile; got %d rows, %v", len(rows), e)
	}
}
