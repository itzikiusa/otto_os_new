package channels

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSourceSlackSweepOnlyStaleOwnedPrefix(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "otto-slack-old-file")
	fresh := filepath.Join(dir, "otto-slack-new-file")
	other := filepath.Join(dir, "other-file")
	for _, path := range []string{old, fresh, other} {
		if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Now().Add(-48 * time.Hour)
	for _, path := range []string{old, other} {
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	if n := sweepSlackAttachments(dir, 24*time.Hour); n != 1 {
		t.Fatal(n)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, path := range []string{fresh, other} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
}
func TestSlackActualAttachmentBoundedStreamingAndFailureCleanup(t *testing.T) {
	dir := t.TempDir()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("missing auth")
		}
		switch r.URL.Path {
		case "/normal":
			fmt.Fprint(w, "binary\x00payload")
		case "/large":
			w.Header().Set("Content-Length", fmt.Sprint(slackMaxDownloadBytes+1))
		case "/chunked-large":
			chunk := make([]byte, 512*1024)
			for written := int64(0); written <= slackMaxDownloadBytes; written += int64(len(chunk)) {
				if _, err := w.Write(chunk); err != nil {
					return
				}
				w.(http.Flusher).Flush()
			}
		case "/truncated":
			w.Header().Set("Content-Length", "100")
			fmt.Fprint(w, "partial")
		default:
			w.WriteHeader(403)
		}
	}))
	defer server.Close()
	path, err := downloadSlackFile(context.Background(), server.Client(), dir, server.URL+"/normal", "fixture", "F1", "../../name.bin")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(path) != dir || filepath.Base(path) != "otto-slack-F1-.._.._name.bin" {
		t.Fatal(path)
	}
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != "binary\x00payload" {
		t.Fatal(raw, err)
	}
	for _, route := range []string{"large", "truncated", "chunked-large"} {
		if _, err := downloadSlackFile(context.Background(), server.Client(), dir, server.URL+"/"+route, "fixture", route, "file"); err == nil {
			t.Fatal("failed transfer accepted", route)
		}
		if _, err := os.Stat(filepath.Join(dir, "otto-slack-"+route+"-file")); !os.IsNotExist(err) {
			t.Fatal(route, err)
		}
	}
	content := slackEvent(t, `{"files":[{"id":"F2","name":"missing","mimetype":"text/plain","url_private":"`+server.URL+`/denied","permalink":"https://example.invalid/fixture"},{"name":"no-url"}]}`)
	note := collectSlackAttachments(context.Background(), server.Client(), dir, content, "fixture")
	if !strings.Contains(note, "could not download automatically; URL: https://example.invalid/fixture") || !strings.Contains(note, "no download URL available") {
		t.Fatal(note)
	}
}
