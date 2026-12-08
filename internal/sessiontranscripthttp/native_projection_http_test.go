package sessiontranscripthttp

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/transcript"
)

type nativeTranscriptReader interface {
	NativeTranscript(context.Context, string) (transcript.Transcript, error)
}

// This is a durable read fixture, not a fake live process or native ACK. Root
// composes the real native backend/migration before this cohort's GREEN run.
func persistedNativeProjection(t *testing.T, f *fixture) sessionmodel.Session {
	t.Helper()
	h := f.handler.(*handler)
	if _, ok := any(h.o.Manager).(nativeTranscriptReader); !ok {
		t.Fatal("actual Manager has no authoritative native projection read; HTTP must not substitute disk/live-tail output")
	}
	thread := "11111111-1111-4111-8111-111111111111"
	row, err := f.repo.Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: f.row.WorkspaceID, Kind: sessionmodel.Agent, Provider: "codex", Title: "durable native read", CWD: f.row.CWD, CreatedBy: f.row.CreatedBy, ProviderSessionID: &thread, Meta: json.RawMessage(`{"agent_transport":"codex_app_server"}`)})
	if err != nil {
		t.Fatal(err)
	}
	err = f.store.WithWrite(context.Background(), func(tx *sql.Tx) error {
		if _, e := tx.Exec(`INSERT INTO session_agent_state(session_id,epoch,phase,thread_id,revision,transcript_revision) VALUES(?,3,'disconnected',?,9,7)`, row.ID, thread); e != nil {
			return e
		}
		if _, e := tx.Exec(`INSERT INTO session_native_turns(session_id,thread_id,turn_id,status) VALUES(?,?,?,'completed')`, row.ID, thread, "turn-1"); e != nil {
			return e
		}
		_, e := tx.Exec(`INSERT INTO session_native_items(session_id,thread_id,turn_id,item_id,kind,body_json,complete) VALUES(?,?,?,?,?,?,1)`, row.ID, thread, "turn-1", "answer-1", "agentMessage", `{"id":"answer-1","type":"agentMessage","text":"native-authoritative"}`)
		return e
	})
	if err != nil {
		t.Fatal("coherent backend migration is required for actual durable projection fixture:", err)
	}
	decoy := filepath.Join(f.dir, "decoy-native-rollout.jsonl")
	bytes := `{"type":"session_meta","payload":{"id":"` + thread + `","cwd":"/private/fixture"}}` + "\n" + `{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"DISK_DECOY_MUST_NOT_MERGE"}]}}` + "\n"
	if err = os.WriteFile(decoy, []byte(bytes), 0600); err != nil {
		t.Fatal(err)
	}
	if err = f.repo.SetTranscriptPath(context.Background(), row.ID, decoy); err != nil {
		t.Fatal(err)
	}
	return row
}

func TestNativeProjectionHTTPUsesSingleDurableAuthority(t *testing.T) {
	f := setup(t)
	row := persistedNativeProjection(t, f)
	path := "/api/v1/sessions/" + row.ID + "/transcript"
	w := f.get(t, "owner", path)
	if w.Code != 200 {
		t.Fatalf("native read=%d %s", w.Code, w.Body.String())
	}
	var got transcript.Transcript
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.SessionID == nil || *got.SessionID != *row.ProviderSessionID || got.Provider != transcript.ProviderCodex || got.Cursor != "7" || got.HasEarlier || got.UnavailableReason != nil || len(got.Turns) != 1 {
		t.Fatalf("normalized native snapshot=%s", w.Body.String())
	}
	if got.Turns[0].ID != "turn-1/answer-1" || len(got.Turns[0].Blocks) != 1 || got.Turns[0].Blocks[0].MD != "native-authoritative" || strings.Contains(w.Body.String(), "DISK_DECOY") {
		t.Fatalf("native/disk source confusion=%s", w.Body.String())
	}
	if f.handler.(*handler).o.Manager.IsLive(row.ID) {
		t.Fatal("read resumed a native process")
	}
	fresh, err := f.repo.Get(context.Background(), row.ID)
	if err != nil || fresh.ProviderSessionID == nil || *fresh.ProviderSessionID != *row.ProviderSessionID {
		t.Fatal("read changed provider attribution", fresh, err)
	}
}

func TestNativeProjectionHTTPRejectsDiskPagingAndPreservesReadPolicy(t *testing.T) {
	f := setup(t)
	row := persistedNativeProjection(t, f)
	path := "/api/v1/sessions/" + row.ID + "/transcript"
	for _, query := range []string{"?before=0", "?before=7", "?sub=agent-one", "?limit=60", "?limit=500"} {
		w := f.get(t, "owner", path+query)
		if w.Code != 400 {
			t.Fatalf("native snapshot silently accepts unsupported disk query %s: %d %s", query, w.Code, w.Body.String())
		}
	}
	for _, user := range []string{"", "viewer"} {
		w := f.get(t, user, path)
		want := 403
		if user == "" {
			want = 401
		}
		if w.Code != want {
			t.Fatalf("native read policy user=%q got=%d want=%d", user, w.Code, want)
		}
		if strings.Contains(w.Body.String(), "native-authoritative") {
			t.Fatal("native content escaped read policy")
		}
	}
}
