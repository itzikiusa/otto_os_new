package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

// Pinned reqwest 0.13.5 Policy::default is limited(10); redirect.rs:135-139
// excludes the initial URL and rejects previous.len()>10, preserving ten hops.
func TestReviewRemoteMemorySourceRedirectLimit(t *testing.T) {
	for _, hops := range []int{9, 10, 11} {
		t.Run(fmt.Sprint(hops), func(t *testing.T) {
			h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				remaining, e := strconv.Atoi(r.URL.Query().Get("remaining"))
				if e != nil {
					t.Error(e)
					w.WriteHeader(400)
					return
				}
				if remaining > 0 {
					w.Header().Set("Location", "/chain?remaining="+strconv.Itoa(remaining-1))
					w.WriteHeader(302)
					return
				}
				_ = json.NewEncoder(w).Encode(remoteFixtureMemory("m"))
			}))
			defer h.Close()
			c := NewRemoteClient(h.URL, "private-review-token")
			defer c.Close()
			_, e := c.Get(context.Background(), "ws", "m?remaining="+strconv.Itoa(hops))
			if (e != nil) != (hops > 10) {
				t.Fatalf("%d redirects: error %v; source follows at most ten", hops, e)
			}
		})
	}
}
