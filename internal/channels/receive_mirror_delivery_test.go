package channels

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestSourceMirrorDeliveryRetainsUploadAndNoFalseAttachment(t *testing.T) {
	var mu sync.Mutex
	uploads, sends := 0, 0
	uploadFail, sendFail := true, false
	var last string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "sendDocument"):
			uploads++
			if uploadFail {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(429)
				io.WriteString(w, `{"ok":false,"description":"Too Many Requests"}`)
				return
			}
			io.WriteString(w, `{"ok":true,"result":{"message_id":1,"chat":{"id":1}}}`)
		case strings.HasSuffix(r.URL.Path, "sendMessage"):
			sends++
			var v map[string]any
			_ = json.NewDecoder(r.Body).Decode(&v)
			last, _ = v["text"].(string)
			if sendFail {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(429)
				io.WriteString(w, `{"ok":false,"description":"Too Many Requests"}`)
				return
			}
			io.WriteString(w, `{"ok":true,"result":{"message_id":2,"chat":{"id":1}}}`)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	a := telegramAt("private-fixture", srv.URL, srv.Client(), srv.Client())
	d := mirrorDelivery{text: strings.Repeat("x", 2000)}
	if e := d.attempt(context.Background(), a, "c", nil); e == nil || classifySendError(e) != feedRateLimited {
		t.Fatal(e)
	}
	mu.Lock()
	if uploads != 1 || sends != 0 {
		t.Fatal(uploads, sends)
	}
	uploadFail = false
	sendFail = true
	mu.Unlock()
	if e := d.attempt(context.Background(), a, "c", nil); e == nil {
		t.Fatal("send rejection")
	}
	mu.Lock()
	if uploads != 2 || sends != 1 || !strings.Contains(last, "full reply attached") {
		t.Fatal(uploads, sends, last)
	}
	sendFail = false
	mu.Unlock()
	if e := d.attempt(context.Background(), a, "c", nil); e != nil {
		t.Fatal(e)
	}
	mu.Lock()
	defer mu.Unlock()
	if uploads != 2 || sends != 2 {
		t.Fatal("accepted upload repeated", uploads, sends)
	}
}
