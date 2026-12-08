package channels

import (
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSharedSourceHTTPDoesNotNegotiateOrDecodeCompression(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Accept-Encoding"); got != "" {
			t.Error("source reqwest compression feature disabled", got)
		}
		w.Header().Set("Content-Encoding", "gzip")
		z := gzip.NewWriter(w)
		_, _ = z.Write([]byte(`{"ok":true,"result":[]}`))
		_ = z.Close()
	}))
	defer server.Close()
	client := buildHTTPClient(time.Second)
	req, _ := http.NewRequestWithContext(context.Background(), "GET", server.URL, nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := responseBytes(resp)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) < 2 || raw[0] != 0x1f || raw[1] != 0x8b || resp.Uncompressed {
		t.Fatal("compressed raw response silently decoded")
	}
}
