package memory

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Reqwest strips from the current request's headers; later redirects cannot
// restore the original bearer. Go net/http recopies initial headers, and its
// built-in sensitive-header policy ignores a port-only authority difference.
func TestReviewRemoteMemoryRedirectCannotRestoreStrippedBearer(t *testing.T) {
	seen := make(chan string, 2)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Header.Get("Authorization")
		if r.URL.Path == "/first" {
			w.Header().Set("Location", "/second")
			w.WriteHeader(302)
			return
		}
		_ = json.NewEncoder(w).Encode(remoteFixtureMemory("m"))
	}))
	defer target.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer private-review-capability" {
			t.Error("missing initial credential")
		}
		w.Header().Set("Location", target.URL+"/first")
		w.WriteHeader(302)
	}))
	defer origin.Close()
	c := NewRemoteClient(origin.URL, "private-review-capability")
	defer c.Close()
	if _, e := c.Get(context.Background(), "ws", "m"); e != nil {
		t.Fatal(e)
	}
	for hop := 1; hop <= 2; hop++ {
		select {
		case got := <-seen:
			if got != "" {
				t.Errorf("target hop %d received restored bearer after source strips authority change", hop)
			}
		default:
			t.Fatalf("private target hop %d was not reached", hop)
		}
	}
}
