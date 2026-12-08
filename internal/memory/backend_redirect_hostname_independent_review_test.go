package memory

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Source url::Url canonicalizes DNS names before reqwest compares host_str.
// This fixture resolves neither name: every dial is forced to its owned peer.
func TestReviewRemoteMemorySameCanonicalHostnameKeepsBearer(t *testing.T) {
	final := make(chan string, 1)
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/final" {
			w.Header().Set("Location", "http://REVIEW.invalid:12345/final")
			w.WriteHeader(302)
			return
		}
		final <- r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(remoteFixtureMemory("m"))
	}))
	defer host.Close()
	c := NewRemoteClient("http://review.invalid:12345", "private-review-token")
	defer c.Close()
	transport := c.http.Transport.(*http.Transport)
	transport.Proxy = nil
	transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", host.Listener.Addr().String())
	}
	if _, e := c.Get(context.Background(), "ws", "m"); e != nil {
		t.Fatal(e)
	}
	select {
	case got := <-final:
		if got != "Bearer private-review-token" {
			t.Fatal("source preserves bearer for same canonical hostname")
		}
	default:
		t.Fatal("canonical same-origin redirect did not reach owned peer")
	}
}
