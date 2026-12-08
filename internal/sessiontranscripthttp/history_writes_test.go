package sessiontranscripthttp

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"otto/internal/events"
	"otto/internal/sessionmodel"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestImportUsesActualRepoReconnectableAndCreatedEvent(t *testing.T) {
	f := setup(t)
	dir := filepath.Join(f.dir, "e2e-transcripts", "claude", "project")
	os.MkdirAll(dir, 0700)
	path := filepath.Join(dir, "native-import-id.jsonl")
	raw := `{"type":"user","sessionId":"native-import-id","cwd":"/private/outside-workspace-valid","message":{"content":"source imported prompt"}}` + "\n"
	os.WriteFile(path, []byte(raw), 0600)
	sub := f.bus.Subscribe()
	defer sub.Close()
	call := func(provider string) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(map[string]string{"provider": provider, "transcript_path": path})
		r := httptest.NewRequest("POST", "/api/v1/workspaces/"+f.row.WorkspaceID+"/history/import", strings.NewReader(string(raw)))
		r.Header.Set("X-Fixture-User", "root")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		f.handler.ServeHTTP(w, r)
		return w
	}
	w := call("future-provider")
	var s sessionmodel.Session
	json.Unmarshal(w.Body.Bytes(), &s)
	if w.Code != 200 || s.Provider != "claude" || s.ProviderSessionID == nil || *s.ProviderSessionID != "native-import-id" || s.Status != sessionmodel.Reconnectable || s.CWD != "/private/outside-workspace-valid" {
		t.Fatalf("import %d %s", w.Code, w.Body.String())
	}
	event, e := sub.TryRecv()
	if e != nil {
		t.Fatal(e)
	}
	if _, ok := event.(events.SessionCreated); !ok {
		t.Fatal(event)
	}
	persisted, e := f.repo.TranscriptPath(context.Background(), s.ID)
	if e != nil || persisted == nil || *persisted != path {
		t.Fatal(persisted, e)
	}
	w = call("claude")
	var again sessionmodel.Session
	json.Unmarshal(w.Body.Bytes(), &again)
	if w.Code != 200 || again.ID != s.ID {
		t.Fatalf("idempotent %d %s", w.Code, w.Body.String())
	}
	w = call("codex")
	if w.Code != 400 || !strings.Contains(w.Body.String(), "provider does not match") {
		t.Fatalf("mismatch %d %s", w.Code, w.Body.String())
	}
}
func TestRescanStartsRealBoundedIndexAndProgress(t *testing.T) {
	f := setup(t)
	dir := filepath.Join(f.dir, "e2e-transcripts", "claude", "project")
	os.MkdirAll(dir, 0700)
	os.WriteFile(filepath.Join(dir, "scan-private.jsonl"), []byte("{}\n"), 0600)
	sub := f.bus.Subscribe()
	defer sub.Close()
	r := httptest.NewRequest("POST", "/api/v1/workspaces/"+f.row.WorkspaceID+"/history/rescan", nil)
	r.Header.Set("X-Fixture-User", "root")
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	if w.Code != 202 {
		t.Fatalf("rescan %d %s", w.Code, w.Body.String())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for {
		ev, e := sub.Recv(ctx)
		if e != nil {
			t.Fatal(e)
		}
		p, ok := ev.(events.HistoryIndexProgress)
		if ok && p.Done {
			if p.WorkspaceID != f.row.WorkspaceID || p.Total != 1 || p.Scanned != 1 {
				t.Fatal(p)
			}
			break
		}
	}
	var count int
	if e := f.store.Reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM transcript_index").Scan(&count); e != nil || count != 1 {
		t.Fatal(count, e)
	}
}
