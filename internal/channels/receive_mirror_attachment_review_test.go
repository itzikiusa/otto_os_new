package channels

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIndependentMirrorMissingAttachmentNoteDoesNotDiscloseFullLocalPath(t *testing.T) {
	m, _, _ := mirrorFixture(t)
	cwd := t.TempDir()
	raw := filepath.Join(cwd, "private-fixture-only-directory", "missing-report.md")
	notes := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var v map[string]any
		if e := json.NewDecoder(r.Body).Decode(&v); e != nil {
			t.Error(e)
			w.WriteHeader(500)
			return
		}
		note, _ := v["text"].(string)
		notes <- note
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1,"chat":{"id":1}}}`))
	}))
	defer srv.Close()
	a := telegramAt("private-fixture", srv.URL, srv.Client(), srv.Client())
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	m.uploadFile(ctx, mirrorDestination{adapter: a, chat: "fixture-chat"}, raw, cwd)
	select {
	case note := <-notes:
		if !strings.Contains(note, "did not attach `missing-report.md`: cannot resolve path:") {
			t.Fatal("source refusal shape missing", note)
		}
		// Source std::io::Error Display has errno text but no io::PathError path.
		// upload_file_path discloses the basename only; the full path is log-only.
		if strings.Contains(note, cwd) || strings.Contains(note, "private-fixture-only-directory") {
			t.Fatalf("outbound attachment refusal disclosed full private path: %s", note)
		}
	case <-ctx.Done():
		t.Fatal("actual refusal notice was not posted")
	}
}
