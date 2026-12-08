package memory

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

func TestRemoteSourceStatusDisplayCanonicalReason(t *testing.T) {
	for _, tc := range []struct {
		code   int
		reason string
	}{{413, "Payload Too Large"}, {414, "URI Too Long"}, {416, "Range Not Satisfiable"}, {499, "<unknown status code>"}} {
		t.Run(strconv.Itoa(tc.code), func(t *testing.T) {
			h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.code)
				_, _ = w.Write([]byte("source body"))
			}))
			defer h.Close()
			c := NewRemoteClient(h.URL, "")
			defer c.Close()
			_, e := c.Get(context.Background(), "w", "m")
			want := "upstream: remote memory " + strconv.Itoa(tc.code) + " " + tc.reason + ": source body"
			if e == nil || e.Error() != want {
				t.Fatal(e, want)
			}
			e = c.Forget(context.Background(), "w", "m")
			want = "upstream: remote memory delete " + strconv.Itoa(tc.code) + " " + tc.reason
			if e == nil || e.Error() != want {
				t.Fatal(e, want)
			}
		})
	}
}
