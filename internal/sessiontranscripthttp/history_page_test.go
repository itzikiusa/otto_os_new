package sessiontranscripthttp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"os"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/transcript"
	"path/filepath"
	"testing"
)

func TestHistoryPageRealCandidatesAndScopeBoundCursor(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	p := filepath.Join(t.TempDir(), "persisted.jsonl")
	os.WriteFile(p, []byte("{\"type\":\"user\",\"message\":{\"content\":\"private history\"}}\n"), 0600)
	f.repo.SetTranscriptPath(ctx, f.row.ID, p)
	for _, title := range []string{"second needle", "third needle"} {
		s, e := f.repo.Create(ctx, sessionsrepo.NewSession{WorkspaceID: f.row.WorkspaceID, Kind: sessionmodel.Agent, Provider: "claude", Title: title, CWD: f.row.CWD, CreatedBy: f.users["owner"].ID, Meta: json.RawMessage(`{}`)})
		if e != nil {
			t.Fatal(e)
		}
		f.repo.SetTranscriptPath(ctx, s.ID, p)
	}
	base := "/api/v1/workspaces/" + f.row.WorkspaceID + "/history/page?limit=1"
	cursor := ""
	ids := map[string]bool{}
	firstCursor := ""
	for i := 0; i < 5; i++ {
		target := base
		if cursor != "" {
			target += "&cursor=" + url.QueryEscape(cursor)
		}
		w := f.get(t, "owner", target)
		var page struct {
			Entries    []transcript.HistoryEntry `json:"entries"`
			NextCursor *string                   `json:"next_cursor"`
		}
		if e := json.Unmarshal(w.Body.Bytes(), &page); e != nil {
			t.Fatalf("page %d %s", w.Code, w.Body.String())
		}
		if w.Code != 200 || len(page.Entries) != 1 || page.Entries[0].SessionID == nil {
			t.Fatalf("page %d %s", w.Code, w.Body.String())
		}
		id := *page.Entries[0].SessionID
		if ids[id] {
			t.Fatal("repeated cursor", id)
		}
		ids[id] = true
		if page.NextCursor == nil {
			break
		}
		cursor = *page.NextCursor
		if firstCursor == "" {
			firstCursor = cursor
		}
	}
	if len(ids) != 3 || firstCursor == "" {
		t.Fatal(ids, firstCursor)
	}
	if w := f.get(t, "root", base+"&cursor="+url.QueryEscape(firstCursor)); w.Code != 400 {
		t.Fatalf("scope cursor %d %s", w.Code, w.Body.String())
	}
	if w := f.get(t, "owner", base+"&q=changed&cursor="+url.QueryEscape(firstCursor)); w.Code != 400 {
		t.Fatalf("filter cursor %d %s", w.Code, w.Body.String())
	}
	w := f.get(t, "owner", "/api/v1/workspaces/"+f.row.WorkspaceID+"/history?q=needle")
	var legacy []transcript.HistoryEntry
	json.Unmarshal(w.Body.Bytes(), &legacy)
	if w.Code != 200 || len(legacy) != 2 {
		t.Fatalf("legacy search %d %s", w.Code, w.Body.String())
	}
	w = f.get(t, "viewer", base)
	if w.Code != 200 || !json.Valid(w.Body.Bytes()) {
		t.Fatal(w.Code, w.Body.String())
	}
	var own struct {
		Entries []transcript.HistoryEntry `json:"entries"`
	}
	json.Unmarshal(w.Body.Bytes(), &own)
	if len(own.Entries) != 0 {
		t.Fatal("history leaked another owner")
	}
}

func TestCursorSerializationKeepsSourceUnicodeAndFieldOrder(t *testing.T) {
	encoded := encodeCursor(historyCursor{1, "scope", "at", "path:line\u2028break"})
	if encoded == nil {
		t.Fatal("missing cursor")
	}
	raw, e := base64.RawURLEncoding.DecodeString(*encoded)
	want := "{\"version\":1,\"scope\":\"scope\",\"at\":\"at\",\"key\":\"path:line\u2028break\"}"
	if e != nil || string(raw) != want {
		t.Fatalf("source cursor serialization %q", raw)
	}
}
