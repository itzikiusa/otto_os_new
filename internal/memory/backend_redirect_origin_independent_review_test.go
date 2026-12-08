package memory

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Reqwest compares port_or_known_default, so explicit :80 and omitted HTTP
// port remain the same origin. Logical :80 is dialed ONLY to this owned peer;
// the test never opens or contacts a real default-port service.
func TestReviewRemoteMemorySameEffectiveOriginKeepsBearer(t *testing.T) {
	final := make(chan string, 1)
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/final" {
			w.Header().Set("Location", "http://127.0.0.1:80/final")
			w.WriteHeader(302)
			return
		}
		final <- r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(remoteFixtureMemory("m"))
	}))
	defer host.Close()
	c := NewRemoteClient("http://127.0.0.1:80", "private-review-token")
	defer c.Close()
	c.http.Transport.(*http.Transport).DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", host.Listener.Addr().String())
	}
	if _, e := c.Get(context.Background(), "ws", "m"); e != nil {
		t.Fatal(e)
	}
	select {
	case got := <-final:
		if got != "Bearer private-review-token" {
			t.Fatal("source preserves bearer for same effective origin")
		}
	default:
		t.Fatal("same-origin redirect did not reach owned peer")
	}
}
