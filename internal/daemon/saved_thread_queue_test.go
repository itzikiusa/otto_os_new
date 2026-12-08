package daemon

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/state"
)

const mountedSavedQueueThread = "/api/v1/runtime-sessions/queue"
const mountedSavedQueueURL = mountedSavedQueueThread + "/queue/edit%2Fpdf"
const mountedSavedQueueEntry = `{"id":"edit/pdf","created_at":"2025-12-01T00:00:00Z","error":"fixture paused","req":{"text":"restore this draft","provider":"private execution model","images":[{"mime":"image/png","name":"capture.png","data_base64":"iVBORw0KGgo="}],"files":[{"mime":"application/pdf","name":"fixture.pdf","data_base64":"JVBERi0xLjcK","path":"/fixture/private/queue-file"}]}}`
const mountedSavedQueueSibling = `{ "id":"keep", "created_at":"2025-12-01T00:00:01Z", "req":{"text":"leave this queued","images":[{"mime":"image/png","data_base64":"cHJpdmF0ZS1zaWJsaW5n"}],"fresh_context":true}, "wake":{"fixture":"untouched <wake>"} }`
const mountedSavedQueuePayload = "[" + mountedSavedQueueEntry + "," + mountedSavedQueueSibling + "]"

type savedQueueTestFixture struct {
	store         *state.Store
	grants        *access.GrantsRepo
	tokens        *auth.Repo
	router        http.Handler
	owner, peer   string
	admin, ledger string
}

func mountSavedQueueFixture(t *testing.T, bus *events.Bus) savedQueueTestFixture {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "otto.db")
	ledger := seedMCPReleaseProfile(t, path, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES
			 ('owner','owner','disabled','Owner',0,'2025-12-01T00:00:00Z'),('peer','peer','disabled','Peer',0,'2025-12-01T00:00:00Z'),
			 ('admin','admin','disabled','Admin',0,'2025-12-01T00:00:00Z');
			 INSERT INTO workspaces(id,name,root_path,created_at) VALUES('shared','Shared','/fixture/shared','2025-12-01T00:00:00Z');
			 INSERT INTO workspace_members(workspace_id,user_id,role) VALUES
			 ('shared','owner','editor'),('shared','peer','editor'),('shared','admin','admin');
			 INSERT INTO user_feature_grants(user_id,feature,capability) VALUES ('owner','agents','edit'),('peer','agents','edit'),('admin','agents','edit');
			 INSERT INTO agent_runtime_sessions
			 (id,workspace_id,provider,title,cwd,closed,created_by,created_at,last_active_at,last_seq,seq_reserved,native_thread_id,meta)
			 VALUES('queue','shared','codex','Archived','/fixture/shared',1,'owner','2025-12-01T00:00:00Z',
			  '2025-12-01T01:00:00Z',42,500,'native-fixture','{"thread_pinned":true}'),
			 ('open','shared','codex','Open','/fixture/shared',0,'owner','2025-12-01T00:00:00Z',
			  '2025-12-01T01:00:00Z',42,500,'native-open',NULL);
			 INSERT INTO agent_runtime_entities(session_id,kind,entity_id,sequence,payload_json) VALUES
			 ('queue','turn','retained-turn',41,'{"id":"retained-turn","ordinal":1,"status":"completed","started_at":null,"completed_at":null}'),
			 ('queue','turn_item','retained-item',42,'{"id":"retained-item","ordinal":1,"turn_id":"retained-turn","status":"completed","type":"user_message","text":"saved transcript"}'),
			 ('open','go_continuation','control',0,'{"generation":"unconfirmed-generation","phase":"dormant"}');`); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO agent_runtime_entities(session_id,kind,entity_id,sequence,payload_json)
			VALUES ('queue','queue','queue',43,?),('open','queue','queue',43,?)`, mountedSavedQueuePayload, mountedSavedQueuePayload)
		return err
	})
	store, err := state.OpenExistingProfile(ctx, path, state.ExistingRelease0710)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	tokens := auth.New(store)
	grants := access.NewGrantsRepo(store).WithCache(access.NewGrantCache())
	issue := func(user string) string {
		t.Helper()
		token, err := tokens.Issue(ctx, user)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	router := newRouter()
	mountSavedClosedThreads(router, store, tokens, grants, savedThreadMountOptions{queueBus: bus})
	return savedQueueTestFixture{store: store, grants: grants, tokens: tokens, router: router,
		owner: issue("owner"), peer: issue("peer"), admin: issue("admin"), ledger: ledger}
}

func TestMountedSavedClosedQueueDropReturnsOriginalDraftOnce(t *testing.T) {
	f := mountSavedQueueFixture(t, nil)
	detail := call(t, f.router, http.MethodGet, mountedSavedQueueThread, "", f.owner, nil)
	status(t, detail, http.StatusOK)
	lifecycle, _ := jsonBody(t, detail)["lifecycle_actions"].(map[string]any)
	if lifecycle["queue_delivery"] != false {
		t.Fatalf("adopted saved row advertises queue delivery: %s", detail.Body.String())
	}
	status(t, call(t, f.router, http.MethodPost, mountedSavedQueueURL, `{"delivery":"queue"}`, f.owner, nil), http.StatusMethodNotAllowed)
	status(t, call(t, f.router, http.MethodDelete, "/api/v1/runtime-sessions/open/queue/edit%2Fpdf", "", f.owner, nil), http.StatusNotFound)
	if _, err := f.store.Writer.Exec(`CREATE TRIGGER reject_queue_commit BEFORE UPDATE OF last_seq ON agent_runtime_sessions
		WHEN NEW.id='queue' BEGIN SELECT RAISE(ABORT,'synthetic queue commit refusal'); END`); err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.router, http.MethodDelete, mountedSavedQueueURL, "", f.owner, nil), http.StatusInternalServerError)
	assertMountedSavedQueue(t, f, mountedSavedQueuePayload, 42, 500, 43, 0)
	if _, err := f.store.Writer.Exec(`DROP TRIGGER reject_queue_commit`); err != nil {
		t.Fatal(err)
	}
	results := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() {
			results <- call(t, f.router, http.MethodDelete, mountedSavedQueueURL, "", f.owner, nil)
		}()
	}
	var removed, missing int
	for range 2 {
		select {
		case response := <-results:
			switch response.Code {
			case http.StatusOK:
				removed++
				want := map[string]any{"ok": true, "text": "restore this draft",
					"images": []any{map[string]any{"mime": "image/png", "name": "capture.png", "data_base64": "iVBORw0KGgo="}},
					"files":  []any{map[string]any{"mime": "application/pdf", "name": "fixture.pdf", "data_base64": "JVBERi0xLjcK"}}}
				if !reflect.DeepEqual(jsonBody(t, response), want) {
					t.Fatalf("wrong restored draft: %s", response.Body.String())
				}
			case http.StatusNotFound:
				missing++
				if !strings.Contains(response.Body.String(), "that message is no longer queued") {
					t.Fatalf("wrong missing queue error: %s", response.Body.String())
				}
			default:
				t.Fatalf("queue remove returned %d: %s", response.Code, response.Body.String())
			}
		case <-time.After(4 * time.Second):
			t.Fatal("timed out waiting for mounted queue removal")
		}
	}
	if removed != 1 || missing != 1 {
		t.Fatalf("same queue ID returned %d restored payloads and %d missing responses", removed, missing)
	}
	assertMountedSavedQueue(t, f, "["+mountedSavedQueueSibling+"]", 501, 501, 501, 1)
	if mcpReleaseLedgerWitness(t, f.store.Reader) != f.ledger {
		t.Fatal("queue removal changed the release migration ledger")
	}
}

func assertMountedSavedQueue(t *testing.T, f savedQueueTestFixture, want string, last, reserved, projection, journal int) {
	t.Helper()
	var closed bool
	var native, owner, workspace, raw, meta string
	var gotLast, gotReserved, gotProjection, gotJournal int
	if err := f.store.Reader.QueryRow(`SELECT r.closed,r.native_thread_id,r.created_by,r.workspace_id,r.meta,r.last_seq,r.seq_reserved,
		e.sequence,e.payload_json,(SELECT COUNT(*) FROM agent_runtime_entities WHERE session_id=r.id AND kind='go_runtime_event')
		FROM agent_runtime_sessions r JOIN agent_runtime_entities e ON e.session_id=r.id AND e.kind='queue' AND e.entity_id='queue' WHERE r.id='queue'`).
		Scan(&closed, &native, &owner, &workspace, &meta, &gotLast, &gotReserved, &gotProjection, &raw, &gotJournal); err != nil {
		t.Fatal(err)
	}
	if !closed || native != "native-fixture" || owner != "owner" || workspace != "shared" || meta != `{"thread_pinned":true}` ||
		gotLast != last || gotReserved != reserved || gotProjection != projection || gotJournal != journal || raw != want {
		t.Fatal("queue edit changed saved identity, sibling bytes, or committed sequence state")
	}
}
