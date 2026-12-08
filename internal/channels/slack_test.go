package channels

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"otto/internal/channelmodel"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSourceSlackActualFormattedSendEditAndThreeStepBinaryUpload(t *testing.T) {
	var mu sync.Mutex
	steps := []string{}
	binary := []byte{0, 0xff, 0x80, 1, 2}
	var base string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		steps = append(steps, r.URL.Path)
		if r.URL.Path != "/upload" && r.Header.Get("Authorization") != "Bearer synthetic-token" {
			t.Error("missing auth")
		}
		switch r.URL.Path {
		case "/chat.postMessage":
			var m map[string]any
			if e := json.NewDecoder(r.Body).Decode(&m); e != nil {
				t.Error(e)
			}
			if m["text"] != "*bold*" || m["mrkdwn"] != true || m["thread_ts"] != "" || m["channel"] != "C1" {
				t.Error(m)
			}
			io.WriteString(w, `{"ok":true,"ts":"123.4"}`)
		case "/chat.update":
			var m map[string]any
			_ = json.NewDecoder(r.Body).Decode(&m)
			if m["ts"] != "123.4" || m["text"] != "raw **edit**" {
				t.Error(m)
			}
			io.WriteString(w, `{"ok":true}`)
		case "/files.getUploadURLExternal":
			_ = r.ParseForm()
			if r.Form.Get("filename") != "raw.bin" || r.Form.Get("length") != "5" {
				t.Error(r.Form)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "file_id": "F1", "upload_url": base + "/upload?ticket=synthetic-ticket"})
		case "/upload":
			body, _ := io.ReadAll(r.Body)
			if string(body) != string(binary) || r.Header.Get("Authorization") != "" {
				t.Error("raw bytes/auth", body, r.Header)
			}
			w.WriteHeader(200)
		case "/files.completeUploadExternal":
			_ = r.ParseForm()
			if r.Form.Get("channel_id") != "C1" || r.Form.Get("thread_ts") != "" || !strings.Contains(r.Form.Get("files"), `"id":"F1"`) {
				t.Error(r.Form)
			}
			io.WriteString(w, `{"ok":true}`)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	base = server.URL
	a := slackAt("synthetic-token", base, server.Client(), server.Client())
	thread := ""
	id, e := a.SendFormatted(context.Background(), "C1", &thread, "**bold**")
	if e != nil || id != "123.4" {
		t.Fatal(id, e)
	}
	if e := a.Edit(context.Background(), "C1", id, "raw **edit**"); e != nil {
		t.Fatal(e)
	}
	if e := a.Upload(context.Background(), "C1", &thread, "raw.bin", binary); e != nil {
		t.Fatal(e)
	}
	if a.Channel() != channelmodel.Slack || a.SupportsTyping() {
		t.Fatal("channel/typing")
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(steps, ",") != "/chat.postMessage,/chat.update,/files.getUploadURLExternal,/upload,/files.completeUploadExternal" {
		t.Fatal(steps)
	}
}
func TestSourceSlackRetryAfterPreservesU64AndAPIEnvelopeFailures(t *testing.T) {
	for _, tc := range []struct {
		header string
		want   uint64
	}{{"", 1}, {"0", 1}, {"bad", 1}, {" 900 ", 900}, {"+9", 9}, {"18446744073709551615", math.MaxUint64}, {"18446744073709551616", 1}} {
		if got := slackRetryAfter(tc.header); got != tc.want {
			t.Fatal(tc, got)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "18446744073709551615")
		w.WriteHeader(429)
		io.WriteString(w, "not JSON")
	}))
	defer server.Close()
	a := slackAt("synthetic", server.URL, server.Client(), server.Client())
	_, e := a.Send(context.Background(), "C", nil, "text")
	if e == nil || e.Error() != "slack chat.postMessage: ratelimited (retry after "+strconv.FormatUint(math.MaxUint64, 10)+"s)" {
		t.Fatal(e)
	}
}
func TestSourceSlackUploadErrorsScrubReturnedTicketAndClientsAreShared(t *testing.T) {
	var base string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/files.getUploadURLExternal" {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "file_id": "F1", "upload_url": base + "/upload?ticket=private-single-use-ticket"})
			return
		}
		w.WriteHeader(503)
	}))
	defer server.Close()
	base = server.URL
	a := slackAt("synthetic", base, server.Client(), server.Client())
	e := a.Upload(context.Background(), "C", nil, "raw", nil)
	if e == nil || !strings.Contains(e.Error(), "slack upload PUT:") || strings.Contains(e.Error(), "private-single-use-ticket") {
		t.Fatal(e)
	}
	one, two := NewSlackAdapter("one"), NewSlackAdapter("two")
	if one.http != two.http || one.http.Timeout != 30*time.Second || one.upload.Timeout != 120*time.Second {
		t.Fatal("source shared timeout profiles")
	}
}
