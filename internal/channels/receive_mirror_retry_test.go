package channels

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestSourceMirrorActualPrivateReplyRetryBudget(t *testing.T) {
	for _, tc := range []struct {
		errors []string
		calls  int
		ok     bool
	}{{[]string{"ratelimited (retry after 0s)", "ratelimited (retry after 0s)"}, 3, true}, {[]string{"ratelimited (retry after 0s)", "ratelimited (retry after 0s)", "ratelimited (retry after 0s)"}, 3, false}, {[]string{"channel_not_found"}, 1, false}, {[]string{"error sending request: operation timed out"}, 1, false}} {
		t.Run(strings.Join(tc.errors, "/"), func(t *testing.T) {
			var mu sync.Mutex
			n := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				if r.URL.Path != "/chat.postMessage" {
					t.Error(r.URL.Path)
				}
				n++
				if n <= len(tc.errors) {
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": tc.errors[n-1]})
				} else {
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "ts": "accepted"})
				}
			}))
			defer srv.Close()
			a := slackAt("fixture", srv.URL, srv.Client(), srv.Client())
			err := mirrorPostReply(context.Background(), a, "C1", nil, "the answer")
			if (err == nil) != tc.ok {
				t.Fatal(err)
			}
			mu.Lock()
			defer mu.Unlock()
			if n != tc.calls {
				t.Fatal(n, tc.calls)
			}
		})
	}
}
func TestSourceMirrorActualUploadRetriesOnceAndFailureNote(t *testing.T) {
	for _, tc := range []struct {
		errors         []string
		uploads, notes int
		ok             bool
	}{{[]string{"ratelimited (retry after 0s)"}, 2, 0, true}, {[]string{"ratelimited (retry after 0s)", "ratelimited (retry after 0s)"}, 2, 1, false}, {[]string{"operation timed out"}, 1, 1, false}} {
		t.Run(strings.Join(tc.errors, "/"), func(t *testing.T) {
			var mu sync.Mutex
			uploads := 0
			notes := []string{}
			var base string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				switch r.URL.Path {
				case "/files.getUploadURLExternal":
					uploads++
					if uploads <= len(tc.errors) {
						_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": tc.errors[uploads-1]})
					} else {
						_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "file_id": "F1", "upload_url": base + "/upload"})
					}
				case "/upload":
					w.WriteHeader(200)
				case "/files.completeUploadExternal":
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
				case "/chat.postMessage":
					var v map[string]any
					_ = json.NewDecoder(r.Body).Decode(&v)
					s, _ := v["text"].(string)
					notes = append(notes, s)
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "ts": "note"})
				default:
					t.Error(r.URL.Path)
				}
			}))
			defer srv.Close()
			base = srv.URL
			a := slackAt("fixture", base, srv.Client(), srv.Client())
			name := "r.pdf"
			if tc.uploads == 1 {
				name = "big.zip"
			}
			ok := mirrorUploadOrNote(context.Background(), a, "C1", nil, name, []byte("x"))
			mu.Lock()
			defer mu.Unlock()
			if ok != tc.ok || uploads != tc.uploads || len(notes) != tc.notes {
				t.Fatal(ok, uploads, notes)
			}
			if len(notes) > 0 && (!strings.Contains(notes[0], "could not attach `"+name+"`") || !strings.Contains(notes[0], tc.errors[len(tc.errors)-1])) {
				t.Fatal(notes)
			}
		})
	}
}
func TestSourceMirrorActualRefusedAttachmentStillPostsHead(t *testing.T) {
	var mu sync.Mutex
	uploads, sends := 0, 0
	var message string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path == "/files.getUploadURLExternal" {
			uploads++
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "missing_scope"})
			return
		}
		if r.URL.Path != "/chat.postMessage" {
			t.Error(r.URL.Path)
		}
		sends++
		var v map[string]any
		_ = json.NewDecoder(r.Body).Decode(&v)
		message, _ = v["text"].(string)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "ts": "head"})
	}))
	defer srv.Close()
	a := slackAt("fixture", srv.URL, srv.Client(), srv.Client())
	d := mirrorDelivery{text: "HEAD-" + strings.Repeat("x", 1801)}
	for i := 0; i < 2; i++ {
		if e := d.attempt(context.Background(), a, "C1", nil); e != nil {
			t.Fatal(e)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if uploads != 1 || sends != 1 || !strings.HasPrefix(message, "HEAD-") || !strings.Contains(message, "the full reply could not be attached (") || !strings.Contains(message, "missing_scope); open the session in Otto for the rest.") || strings.Contains(message, "📎") {
		t.Fatal(uploads, sends, message)
	}
}
