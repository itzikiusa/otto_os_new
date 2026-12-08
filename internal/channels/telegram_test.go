package channels

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"otto/internal/channelmodel"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSourceTelegramActualParse400FallbackAndReplyWithoutOriginal(t *testing.T) {
	var mu sync.Mutex
	seen := []map[string]any{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/botsynthetic-token/sendMessage" {
			t.Error(r.URL.Path)
		}
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		mu.Lock()
		seen = append(seen, m)
		n := len(seen)
		mu.Unlock()
		if m["reply_to_message_id"] != float64(7) || m["allow_sending_without_reply"] != true {
			t.Error(m)
		}
		if n == 1 {
			w.WriteHeader(400)
			io.WriteString(w, `{"ok":false,"description":"Bad Request: can't parse entities"}`)
		} else {
			io.WriteString(w, `{"ok":true,"result":{"message_id":42,"chat":{"id":1}}}`)
		}
	}))
	defer server.Close()
	a := telegramAt("synthetic-token", server.URL, server.Client(), server.Client())
	thread := "+7"
	id, e := a.SendFormatted(context.Background(), "private-chat", &thread, "**bold** & text")
	if e != nil || id != "42" {
		t.Fatal(id, e)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 || seen[0]["parse_mode"] != "HTML" || seen[0]["text"] != "<b>bold</b> &amp; text" || seen[1]["parse_mode"] != nil || seen[1]["text"] != "**bold** & text" {
		t.Fatal(seen)
	}
}
func TestSourceTelegramStructuredRetryAfterAuthoritativeAndStrictResult(t *testing.T) {
	body := `{"ok":false,"description":"retry after 2","parameters":{"retry_after":18446744073709551615}}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(429); io.WriteString(w, body) }))
	defer server.Close()
	a := telegramAt("synthetic", server.URL, server.Client(), server.Client())
	_, e := a.Send(context.Background(), "c", nil, "text")
	if e == nil || !strings.Contains(e.Error(), "retry after "+strconv.FormatUint(math.MaxUint64, 10)) {
		t.Fatal(e)
	}
	for _, b := range []string{`{"ok":true,"result":{}}`, `{"ok":true,"result":{"message_id":1.0}}`, `{"ok":false,"parameters":{"retry_after":1.0}}`, `{"OK":true}`} {
		if _, e := decodeTelegram([]byte(b), 200, "synthetic", telegramMessageResult); e == nil {
			t.Fatal("invalid envelope accepted", b)
		}
	}
}
func TestSourceTelegramActualBinaryUploadThreadRulesEditAndTyping(t *testing.T) {
	var mu sync.Mutex
	docs := 0
	binary := []byte{0, 0xff, 0x80, 2}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "sendDocument"):
			media, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if media != "multipart/form-data" {
				t.Error(media)
			}
			reader := multipart.NewReader(r.Body, params["boundary"])
			fields := map[string]string{}
			for {
				p, e := reader.NextPart()
				if e == io.EOF {
					break
				}
				if e != nil {
					t.Error(e)
					break
				}
				b, _ := io.ReadAll(p)
				if p.FormName() == "document" {
					if p.FileName() != "private.bin" || p.Header.Get("Content-Type") != "application/octet-stream" || string(b) != string(binary) {
						t.Error(p.Header, b)
					}
				} else {
					fields[p.FormName()] = string(b)
				}
			}
			mu.Lock()
			docs++
			n := docs
			mu.Unlock()
			if fields["chat_id"] != "chat" {
				t.Error(fields)
			}
			if n == 1 {
				if _, ok := fields["reply_to_message_id"]; ok {
					t.Error("invalid thread must omit", fields)
				}
			} else if fields["reply_to_message_id"] != "9" || fields["allow_sending_without_reply"] != "true" {
				t.Error(fields)
			}
			io.WriteString(w, `{"ok":true,"result":{}}`)
		case strings.HasSuffix(r.URL.Path, "editMessageText"):
			w.WriteHeader(400)
			io.WriteString(w, `{"ok":false,"description":"Bad Request: message is not modified"}`)
		case strings.HasSuffix(r.URL.Path, "sendChatAction"):
			var m map[string]any
			_ = json.NewDecoder(r.Body).Decode(&m)
			if m["action"] != "typing" || m["chat_id"] != "chat" {
				t.Error(m)
			}
			io.WriteString(w, `{"ok":true,"result":true}`)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	a := telegramAt("synthetic", server.URL, server.Client(), server.Client())
	bad, good := "bad", "+9"
	for _, p := range []*string{&bad, &good} {
		if e := a.Upload(context.Background(), "chat", p, "private.bin", binary); e != nil {
			t.Fatal(e)
		}
	}
	if e := a.Edit(context.Background(), "chat", "bad", "text"); e != nil {
		t.Fatal(e)
	}
	if e := a.Typing(context.Background(), "chat"); e != nil {
		t.Fatal(e)
	}
	if !a.SupportsTyping() || a.Channel() != channelmodel.Telegram {
		t.Fatal("typing/channel")
	}
}
func TestSourceTelegramTransportErrorScrubsTokenAndSharesTimeoutProfiles(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	base := server.URL
	client := server.Client()
	server.Close()
	a := telegramAt("synthetic-private-token", base, client, client)
	_, e := a.Send(context.Background(), "c", nil, "text")
	if e == nil || strings.Contains(e.Error(), "synthetic-private-token") {
		t.Fatal(e)
	}
	one, two := NewTelegramAdapter("one"), NewTelegramAdapter("two")
	if one.http != two.http || one.http.Timeout != 30*time.Second || one.upload.Timeout != 120*time.Second {
		t.Fatal("source shared profiles")
	}
}
