package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/state"
	"otto/internal/workspaces"
)

type mountedThreadCreateAttempt struct {
	spec       chan SavedThreadCreateSpec
	admitted   chan error
	release    chan struct{}
	connection *mountedThreadCreateConnection
	skipAdmit  bool
}

type mountedThreadResumeAttempt struct {
	expected   SavedThreadResume
	connection SavedThreadConnection
}

type mountedThreadCreateProvider struct {
	attempts chan *mountedThreadCreateAttempt
	reopens  chan mountedThreadResumeAttempt
	creates  atomic.Int32
	resumes  atomic.Int32
}

func (f *mountedThreadCreateProvider) Resume(_ context.Context, saved SavedThreadResume, admit func() error) (SavedThreadConnection, error) {
	f.resumes.Add(1)
	select {
	case attempt := <-f.reopens:
		if saved != attempt.expected {
			return nil, fmt.Errorf("Resume received %+v, want the exact saved routing %+v", saved, attempt.expected)
		}
		for range 2 { // Check the same opening generation before startup and resume.
			if err := admit(); err != nil {
				return nil, err
			}
		}
		return attempt.connection, nil
	default:
		return nil, errors.New("fixture received an unexpected Resume")
	}
}

func (f *mountedThreadCreateProvider) Create(ctx context.Context, spec SavedThreadCreateSpec, admit func() error) (SavedThreadConnection, error) {
	f.creates.Add(1)
	var attempt *mountedThreadCreateAttempt
	select {
	case attempt = <-f.attempts:
	default:
		return nil, errors.New("fixture received an unexpected Create")
	}
	attempt.spec <- spec
	if !attempt.skipAdmit {
		for range 2 { // The trusted starter checks before startup and native create.
			if err := admit(); err != nil {
				attempt.admitted <- err
				return nil, err
			}
		}
		attempt.admitted <- nil
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-attempt.release:
		return attempt.connection, nil
	}
}

type mountedThreadCreateConnection struct {
	key              string
	closed           chan struct{}
	closes           atomic.Int32
	prompts          atomic.Int32
	failNextClose    atomic.Bool
	confirmedStopped atomic.Bool
}

func (c *mountedThreadCreateConnection) NativeThreadID() string { return c.key }

const mountedCreatePrompt = "Fixture first prompt"
const mountedCreateReply = "Fixture accepted answer"

func (c *mountedThreadCreateConnection) Start(_ context.Context, text string, admit func() error) (SavedThreadResult, error) {
	if text != mountedCreatePrompt {
		return nil, errors.New("fixture received different prompt text")
	}
	if err := admit(); err != nil {
		return nil, err
	}
	c.prompts.Add(1)
	return func(context.Context) (string, error) { return mountedCreateReply, nil }, nil
}

const mountedReopenedPrompt = "Fixture resumed prompt"
const mountedReopenedReply = "Fixture resumed answer"

type mountedReopenedThreadConnection struct {
	*mountedThreadCreateConnection
}

func (c *mountedReopenedThreadConnection) Start(_ context.Context, text string, admit func() error) (SavedThreadResult, error) {
	if text != mountedReopenedPrompt {
		return nil, errors.New("resumed connection received different prompt text")
	}
	if err := admit(); err != nil {
		return nil, err
	}
	c.prompts.Add(1)
	return func(context.Context) (string, error) { return mountedReopenedReply, nil }, nil
}

func (c *mountedThreadCreateConnection) Close() error {
	c.closes.Add(1)
	if c.failNextClose.Swap(false) {
		return errors.New("fixture transient Close failure")
	}
	if c.confirmedStopped.CompareAndSwap(false, true) {
		close(c.closed)
	}
	return nil
}

func TestMountedFreshSavedThreadCreatePublishesOnlyAfterTrustedAdmission(t *testing.T) {
	ctx := context.Background()
	fake := &mountedThreadCreateProvider{
		attempts: make(chan *mountedThreadCreateAttempt, 1),
		reopens:  make(chan mountedThreadResumeAttempt, 1),
	}
	f := integrated(t, func(_ *state.Store, options *BootOptions) {
		options.Browser = privateBrowserAdapters(t)
		options.SavedThreadProvider = fake
		options.SavedThreadStarter = fake
	})
	handler := f.app.handler
	admin, adminToken := seedAccount(t, f, "create-thread-admin", true)
	owner, ownerToken := seedAccount(t, f, "create-thread-editor", false)
	viewer, viewerToken := seedAccount(t, f, "create-thread-viewer", false)
	outsider, outsiderToken := seedAccount(t, f, "create-thread-outsider", false)
	root := t.TempDir()
	cwd := filepath.Join(root, "project")
	if err := os.Mkdir(cwd, 0700); err != nil {
		t.Fatal(err)
	}
	workspaceRepo := workspaces.New(f.store)
	workspace, err := workspaceRepo.Create(ctx, "Synthetic Threads project", root, admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := workspaceRepo.SetMember(ctx, workspace.ID, owner.ID, workspaces.Editor); err != nil {
		t.Fatal(err)
	}
	if err := workspaceRepo.SetMember(ctx, workspace.ID, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Writer.ExecContext(ctx, `INSERT INTO user_feature_grants(user_id,feature,capability)
		VALUES (?,'agents','edit'),(?,'agents','edit'),(?,'agents','edit')`, owner.ID, viewer.ID, outsider.ID); err != nil {
		t.Fatal(err)
	}
	const global = "/api/v1/runtime-sessions"
	workspacePath := "/api/v1/workspaces/" + workspace.ID + "/runtime-sessions"
	const title = "Fixture first thread"
	const model = "gpt-5.4"
	const accessMode = "approval-required"
	body, err := json.Marshal(map[string]any{
		"provider": "codex", "cwd": cwd, "title": title, "title_auto": true,
		"model": model, "effort": "high", "access_mode": accessMode,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{viewerToken, outsiderToken} {
		status(t, call(t, handler, http.MethodPost, workspacePath, string(body), token, nil), http.StatusForbidden)
	}
	blockedCWD := call(t, handler, http.MethodPost, workspacePath,
		`{"provider":"codex","cwd":"/","access_mode":"approval-required"}`, ownerToken, nil)
	status(t, blockedCWD, http.StatusBadRequest)
	if fake.creates.Load() != 0 {
		t.Fatal("denied workspace credentials or protected directory entered provider Create")
	}

	begin := func(key string, skipAdmit bool) (*mountedThreadCreateAttempt, <-chan *httptest.ResponseRecorder) {
		t.Helper()
		attempt := &mountedThreadCreateAttempt{
			spec: make(chan SavedThreadCreateSpec, 1), admitted: make(chan error, 1), release: make(chan struct{}, 1),
			connection: &mountedThreadCreateConnection{key: key, closed: make(chan struct{})}, skipAdmit: skipAdmit,
		}
		t.Cleanup(func() { releaseMountedThreadCreate(attempt) })
		fake.attempts <- attempt
		response := make(chan *httptest.ResponseRecorder, 1)
		request := httptest.NewRequest(http.MethodPost, workspacePath, strings.NewReader(string(body)))
		request.Host = "localhost"
		request.RemoteAddr = "127.0.0.1:32123"
		request.Header.Set("Authorization", "Bearer "+ownerToken)
		request.Header.Set("Content-Type", "application/json")
		go func() {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, request)
			response <- w
		}()
		return attempt, response
	}
	assertAbsent := func(id string) {
		t.Helper()
		response := call(t, handler, http.MethodGet, global+"/"+id, "", adminToken, nil)
		status(t, response, http.StatusNotFound)
		var rows int
		if err := f.store.Reader.QueryRowContext(ctx, `SELECT count(*) FROM agent_runtime_sessions WHERE id=?`, id).Scan(&rows); err != nil || rows != 0 {
			t.Fatalf("unpublished thread %q persisted: rows %d, error %v", id, rows, err)
		}
	}
	assertClosed := func(c *mountedThreadCreateConnection) {
		t.Helper()
		select {
		case <-c.closed:
			if c.closes.Load() != 1 {
				t.Fatal("fixture connection was retired more than once")
			}
		case <-time.After(4 * time.Second):
			t.Fatal("expected the owned fake connection to close")
		}
	}

	const native = "fixture-new-native-key"
	accepted, response := begin(native, false)
	spec := awaitMountedThreadCreate(t, accepted.spec, "trusted Create entry")
	if spec.ID == "" || spec.ID == native || spec.Owner != owner.ID || spec.Workspace != workspace.ID ||
		spec.WorkspaceRoot != root || spec.CWD != cwd || spec.Provider != "codex" || spec.NativeThreadID != "" ||
		spec.Model != model || spec.Effort != "high" || !spec.AccessModeExplicit || spec.AccessMode != accessMode {
		t.Fatalf("trusted Create received different identity or launch inputs: %+v", spec)
	}
	if err := awaitMountedThreadCreate(t, accepted.admitted, "trusted admission"); err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{global, workspacePath} {
		list := call(t, handler, http.MethodGet, route, "", ownerToken, nil)
		status(t, list, http.StatusOK)
		if list.Body.String() != "[]" {
			t.Fatalf("held Create leaked into %s: %s", route, list.Body.String())
		}
	}
	assertAbsent(spec.ID)
	releaseMountedThreadCreate(accepted)
	created := awaitMountedThreadCreate(t, response, "201 Create response")
	status(t, created, http.StatusCreated)
	row := jsonBody(t, created)
	if row["id"] != spec.ID || row["created_by"] != owner.ID || row["workspace_id"] != workspace.ID ||
		row["provider"] != "codex" || row["cwd"] != cwd || row["model"] != model || row["effort"] != "high" ||
		row["access_mode"] != accessMode || row["title"] != title || row["title_auto"] != true ||
		row["native_thread_id"] != native || row["last_sequence"] != float64(2) {
		t.Fatalf("Create did not return its authorized, persisted identity and options: %#v", row)
	}
	detail := call(t, handler, http.MethodGet, global+"/"+spec.ID, "", ownerToken, nil)
	status(t, detail, http.StatusOK)
	durable := jsonBody(t, detail)
	if durable["id"] != spec.ID || durable["native_thread_id"] != native || durable["last_sequence"] != float64(2) {
		t.Fatalf("ordinary detail lost the published thread: %#v", durable)
	}
	history := call(t, handler, http.MethodGet, global+"/"+spec.ID+"/events?after_sequence=0", "", ownerToken, nil)
	status(t, history, http.StatusOK)
	snapshot := jsonBody(t, history)
	projection, _ := snapshot["snapshot"].(map[string]any)
	thread, _ := projection["provider_thread"].(map[string]any)
	provider, _ := projection["provider_session"].(map[string]any)
	if snapshot["kind"] != "snapshot" || snapshot["snapshot_sequence"] != float64(2) || thread["native_thread_id"] != native || provider["status"] != "ready" {
		t.Fatalf("first durable Create projection does not replay at sequence 2: %s", history.Body.String())
	}
	if accepted.connection.closes.Load() != 0 {
		t.Fatal("successful Create lost its owned fake connection before the next operation")
	}

	threadPath := global + "/" + spec.ID
	const renameBody = `{"title":"  Fixture ready title  "}`
	status(t, call(t, handler, http.MethodPatch, threadPath, renameBody, outsiderToken, nil), http.StatusForbidden)
	renamed := call(t, handler, http.MethodPatch, threadPath, renameBody, ownerToken, nil)
	status(t, renamed, http.StatusOK)
	delete(durable, "title_auto")
	durable["title"] = "Fixture ready title"
	if got := jsonBody(t, renamed); !reflect.DeepEqual(got, durable) {
		t.Fatalf("idle rename changed fields beyond title: %#v", got)
	}
	const pinAndPark = `{"meta":{"thread_pinned":true,"thread_history":true}}`
	status(t, call(t, handler, http.MethodPatch, threadPath, pinAndPark, outsiderToken, nil), http.StatusForbidden)
	parked := call(t, handler, http.MethodPatch, threadPath, pinAndPark, ownerToken, nil)
	status(t, parked, http.StatusOK)
	durable["meta"] = map[string]any{"thread_pinned": true, "thread_history": true}
	if got := jsonBody(t, parked); !reflect.DeepEqual(got, durable) {
		t.Fatalf("idle metadata edit changed fields beyond saved pin/History: %#v", got)
	}
	listed := call(t, handler, http.MethodGet, workspacePath, "", ownerToken, nil)
	status(t, listed, http.StatusOK)
	var parkedRows []map[string]any
	if err := json.Unmarshal(listed.Body.Bytes(), &parkedRows); err != nil || len(parkedRows) != 1 || !reflect.DeepEqual(parkedRows[0], durable) {
		t.Fatalf("workspace inventory lost the parked same-ID idle row: %s", listed.Body.String())
	}
	unstyled := call(t, handler, http.MethodPatch, threadPath, `{"meta":{"thread_pinned":null,"thread_history":null}}`, ownerToken, nil)
	status(t, unstyled, http.StatusOK)
	delete(durable, "meta")
	if got := jsonBody(t, unstyled); !reflect.DeepEqual(got, durable) {
		t.Fatalf("move back to Active/unpin changed the saved Thread: %#v", got)
	}
	afterRename := call(t, handler, http.MethodGet, threadPath+"/events?after_sequence=0", "", ownerToken, nil)
	status(t, afterRename, http.StatusOK)
	if history.Body.String() != afterRename.Body.String() || accepted.connection.prompts.Load() != 0 || accepted.connection.closes.Load() != 0 ||
		fake.creates.Load() != 1 || fake.resumes.Load() != 0 {
		t.Fatal("idle rename changed saved history or admitted additional provider work")
	}

	prompt := call(t, handler, http.MethodPost, global+"/"+spec.ID+"/prompt", `{"text":"Fixture first prompt"}`, ownerToken, nil)
	status(t, prompt, http.StatusAccepted)
	if got := jsonBody(t, prompt); got["sequence"] != float64(3) || got["turn_id"] == "" || got["turn_id"] == nil {
		t.Fatalf("prompt was not admitted after the two ready events: %#v", got)
	}
	completed := assertMountedThreadCreateCompleted(t, handler, ownerToken, threadPath)
	completedProjection := completed["snapshot"].(map[string]any)
	turn := completedProjection["turns"].([]any)[0].(map[string]any)
	wantClock := map[string]any{"last_turn_started_at": turn["started_at"], "last_turn_ended_at": turn["completed_at"]}
	if wantClock["last_turn_started_at"] == nil || wantClock["last_turn_ended_at"] == nil {
		t.Fatalf("completed turn omitted timing: %#v", turn)
	}
	assertClock := func(row map[string]any) {
		t.Helper()
		if row["id"] != spec.ID || row["last_turn_status"] != "completed" || !reflect.DeepEqual(row["meta"], wantClock) {
			t.Fatalf("saved row did not project the completed turn clock: %#v", row)
		}
	}
	clockDetail := call(t, handler, http.MethodGet, threadPath, "", ownerToken, nil)
	status(t, clockDetail, http.StatusOK)
	assertClock(jsonBody(t, clockDetail))
	clockList := call(t, handler, http.MethodGet, workspacePath, "", ownerToken, nil)
	status(t, clockList, http.StatusOK)
	var clockRows []map[string]any
	if err := json.Unmarshal(clockList.Body.Bytes(), &clockRows); err != nil || len(clockRows) != 1 {
		t.Fatalf("unexpected scoped clock rows: %s, %v", clockList.Body.String(), err)
	}
	assertClock(clockRows[0])
	var persistedTiming int
	if err := f.store.Reader.QueryRowContext(ctx, `SELECT CASE WHEN json_valid(meta) THEN
        json_type(meta,'$.last_turn_started_at') IS NOT NULL OR json_type(meta,'$.last_turn_ended_at') IS NOT NULL
        ELSE 0 END FROM agent_runtime_sessions WHERE id=?`, spec.ID).Scan(&persistedTiming); err != nil || persistedTiming != 0 {
		t.Fatalf("wire timing contaminated saved routing meta: %d, %v", persistedTiming, err)
	}
	assertMountedThreadCreateEvents(t, f.store, spec.ID, native)
	cursor := call(t, handler, http.MethodGet, global+"/"+spec.ID+"/events?after_sequence=1", "", ownerToken, nil)
	status(t, cursor, http.StatusOK)
	cursorBody := jsonBody(t, cursor)
	retained, _ := cursorBody["events"].([]any)
	if cursorBody["kind"] != "events" || len(retained) < 2 {
		t.Fatalf("missing ordered event replay after initial provider-thread update: %s", cursor.Body.String())
	}
	first, _ := retained[0].(map[string]any)
	if first["sequence"] != float64(2) || first["type"] != "provider_session.updated" {
		t.Fatalf("cursor replay did not start with the second ready event: %#v", first)
	}

	completedSequence, ok := completed["snapshot_sequence"].(float64)
	if !ok || completedSequence < 5 {
		t.Fatalf("completed history has no durable cursor: %#v", completed)
	}
	// The installed sidebar marks a finished result seen with an owner-only
	// PATCH containing just thread_seen_at while the provider remains idle.
	const laterRead = "2026-12-06T00:07:00+01:00"
	const staleRead = "2026-12-05T23:06:00Z"
	seenEdit := func(stamp, token string) *httptest.ResponseRecorder {
		t.Helper()
		return call(t, handler, http.MethodPatch, threadPath, `{"meta":{"thread_seen_at":"`+stamp+`"}}`, token, nil)
	}
	status(t, seenEdit(laterRead, outsiderToken), http.StatusForbidden)
	status(t, seenEdit(laterRead, viewerToken), http.StatusForbidden)
	status(t, seenEdit(laterRead, adminToken), http.StatusConflict)
	status(t, call(t, handler, http.MethodPatch, threadPath, `{"meta":{"thread_seen_at":null}}`, ownerToken, nil), http.StatusConflict)
	appliedRead := seenEdit(laterRead, ownerToken)
	status(t, appliedRead, http.StatusOK)
	unchangedRead := seenEdit(staleRead, ownerToken)
	status(t, unchangedRead, http.StatusOK)
	if appliedRead.Body.String() != unchangedRead.Body.String() {
		t.Fatalf("late older window regressed the read marker: %s", unchangedRead.Body.String())
	}
	readNow := call(t, handler, http.MethodGet, threadPath, "", ownerToken, nil)
	status(t, readNow, http.StatusOK)
	rowWithRead := jsonBody(t, readNow)
	metaWithRead, _ := rowWithRead["meta"].(map[string]any)
	if rowWithRead["id"] != spec.ID || rowWithRead["created_by"] != owner.ID ||
		rowWithRead["last_sequence"] != completedSequence || metaWithRead["thread_seen_at"] != laterRead ||
		metaWithRead["last_turn_ended_at"] != wantClock["last_turn_ended_at"] ||
		fake.creates.Load() != 1 || fake.resumes.Load() != 0 || accepted.connection.prompts.Load() != 1 ||
		accepted.connection.closes.Load() != 0 {
		t.Fatalf("owner read marker changed identity, history or transport: %s", readNow.Body.String())
	}
	const editedTitle = "Fixture archived title"
	const seenAt = "2026-12-06T00:00:00Z"
	const editBody = `{"title":"  Fixture archived title  ","meta":{"thread_pinned":true,"thread_history":true,"thread_seen_at":"2026-12-06T00:00:00Z"}}`
	activeEdit := call(t, handler, http.MethodPatch, threadPath, editBody, ownerToken, nil)
	status(t, activeEdit, http.StatusConflict)
	if !strings.Contains(activeEdit.Body.String(), "close this thread before editing") {
		t.Fatalf("active Thread was not refused by the closed-only guard: %s", activeEdit.Body.String())
	}
	closePath := threadPath + "/close"
	status(t, callMountedThreadClose(t, handler, closePath, outsiderToken), http.StatusForbidden)

	// Seed only the queue projection. Close must refuse it without touching its
	// bytes or stopping the otherwise settled connection.
	const queued = `[{"id":"fixture-queued-before-close","created_at":"2026-12-06T00:00:00Z","req":{"text":"Leave this queued"}}]`
	if _, err := f.store.Writer.ExecContext(ctx, `INSERT INTO agent_runtime_entities(session_id,kind,entity_id,sequence,payload_json)
		VALUES (?,'queue','queue',?,?)`, spec.ID, int64(completedSequence), queued); err != nil {
		t.Fatal(err)
	}
	queuedClose := callMountedThreadClose(t, handler, closePath, ownerToken)
	status(t, queuedClose, http.StatusConflict)
	if !strings.Contains(queuedClose.Body.String(), "saved queued messages") {
		t.Fatalf("Close did not refuse the durable queue: %s", queuedClose.Body.String())
	}
	var retainedQueue string
	if err := f.store.Reader.QueryRowContext(ctx, `SELECT payload_json FROM agent_runtime_entities
		WHERE session_id=? AND kind='queue' AND entity_id='queue'`, spec.ID).Scan(&retainedQueue); err != nil || retainedQueue != queued {
		t.Fatalf("refused close changed its queue: %q, error %v", retainedQueue, err)
	}
	if accepted.connection.closes.Load() != 0 {
		t.Fatal("a refused close stopped the owned connection")
	}
	if _, err := f.store.Writer.ExecContext(ctx, `DELETE FROM agent_runtime_entities
		WHERE session_id=? AND kind='queue' AND entity_id='queue'`, spec.ID); err != nil {
		t.Fatal(err)
	}

	closed := callMountedThreadClose(t, handler, closePath, ownerToken)
	status(t, closed, http.StatusOK)
	closedRow := jsonBody(t, closed)
	if closedRow["id"] != spec.ID || closedRow["native_thread_id"] != native || closedRow["created_by"] != owner.ID ||
		closedRow["workspace_id"] != workspace.ID || closedRow["status"] != "closed" || closedRow["last_sequence"] != completedSequence+2 {
		t.Fatalf("Close changed identity or missed its event cursor: %#v", closedRow)
	}
	assertClosed(accepted.connection)
	secondClose := callMountedThreadClose(t, handler, closePath, ownerToken)
	status(t, secondClose, http.StatusOK)
	if repeated := jsonBody(t, secondClose); !reflect.DeepEqual(repeated, closedRow) {
		t.Fatalf("idempotent Close changed the closed row: %#v", repeated)
	}
	status(t, call(t, handler, http.MethodPost, threadPath+"/prompt", `{"text":"Fixture first prompt"}`, ownerToken, nil), http.StatusConflict)
	assertClosed(accepted.connection)

	closedDetail := call(t, handler, http.MethodGet, threadPath, "", ownerToken, nil)
	status(t, closedDetail, http.StatusOK)
	if saved := jsonBody(t, closedDetail); !reflect.DeepEqual(saved, closedRow) {
		t.Fatalf("ordinary detail did not retain the closed thread: %#v", saved)
	}
	closedEvents := call(t, handler, http.MethodGet, fmt.Sprintf("%s/events?after_sequence=%.0f", threadPath, completedSequence), "", ownerToken, nil)
	status(t, closedEvents, http.StatusOK)
	replay := jsonBody(t, closedEvents)
	events, _ := replay["events"].([]any)
	if replay["kind"] != "events" || replay["last_sequence"] != completedSequence+2 || len(events) != 2 {
		t.Fatalf("Close did not append exactly two events: %s", closedEvents.Body.String())
	}
	stopped, _ := events[0].(map[string]any)
	providerSession, _ := stopped["provider_session"].(map[string]any)
	closedEvent, _ := events[1].(map[string]any)
	if stopped["type"] != "provider_session.updated" || stopped["sequence"] != completedSequence+1 ||
		stopped["session_id"] != spec.ID || providerSession["status"] != "stopped" ||
		closedEvent["type"] != "session.closed" || closedEvent["sequence"] != completedSequence+2 || closedEvent["session_id"] != spec.ID {
		t.Fatalf("Close events are missing or out of order: %s", closedEvents.Body.String())
	}
	closedHistory := call(t, handler, http.MethodGet, threadPath+"/events?after_sequence=0", "", ownerToken, nil)
	status(t, closedHistory, http.StatusOK)
	closedReplay := jsonBody(t, closedHistory)
	beforeSnapshot, _ := completed["snapshot"].(map[string]any)
	afterSnapshot, _ := closedReplay["snapshot"].(map[string]any)
	if closedReplay["kind"] != "snapshot" || closedReplay["snapshot_sequence"] != completedSequence+2 {
		t.Fatalf("closed history does not replay at its final cursor: %s", closedHistory.Body.String())
	}
	for _, field := range []string{"provider_thread", "turns", "turn_items"} {
		if beforeSnapshot[field] == nil || !reflect.DeepEqual(beforeSnapshot[field], afterSnapshot[field]) {
			t.Fatalf("Close changed saved %s: %s", field, closedHistory.Body.String())
		}
	}

	status(t, call(t, handler, http.MethodPatch, threadPath, editBody, outsiderToken, nil), http.StatusForbidden)
	assertMountedPassiveThreadEditDenied(t, f.store, handler, ownerToken, owner.ID, workspace.ID, cwd, editBody)
	edited := call(t, handler, http.MethodPatch, threadPath, editBody, ownerToken, nil)
	status(t, edited, http.StatusOK)
	wantEdited := make(map[string]any, len(closedRow)+1)
	for key, value := range closedRow {
		wantEdited[key] = value
	}
	delete(wantEdited, "title_auto")
	wantEdited["title"] = editedTitle
	wantEdited["meta"] = map[string]any{"thread_pinned": true, "thread_history": true, "thread_seen_at": seenAt,
		"last_turn_started_at": wantClock["last_turn_started_at"], "last_turn_ended_at": wantClock["last_turn_ended_at"]}
	if editedRow := jsonBody(t, edited); !reflect.DeepEqual(editedRow, wantEdited) {
		t.Fatalf("saved PATCH changed fields outside title and client metadata: %#v", editedRow)
	}
	readEdited := call(t, handler, http.MethodGet, threadPath, "", ownerToken, nil)
	status(t, readEdited, http.StatusOK)
	if mounted := jsonBody(t, readEdited); !reflect.DeepEqual(mounted, wantEdited) {
		t.Fatalf("ordinary detail did not read back the saved PATCH: %#v", mounted)
	}
	afterEditHistory := call(t, handler, http.MethodGet, threadPath+"/events?after_sequence=0", "", ownerToken, nil)
	status(t, afterEditHistory, http.StatusOK)
	if closedHistory.Body.String() != afterEditHistory.Body.String() {
		t.Fatalf("saved PATCH changed the closed history: %s", afterEditHistory.Body.String())
	}
	var extraEvents int
	if err := f.store.Reader.QueryRowContext(ctx, `SELECT count(*) FROM agent_runtime_entities
		WHERE session_id=? AND kind=? AND sequence>?`, spec.ID, continuationEventKind, int64(completedSequence+2)).Scan(&extraEvents); err != nil || extraEvents != 0 {
		t.Fatalf("saved PATCH appended events after the Close cursor: %d, error %v", extraEvents, err)
	}
	if fake.creates.Load() != 1 || fake.resumes.Load() != 0 || accepted.connection.prompts.Load() != 1 {
		t.Fatal("saved metadata edit triggered provider work")
	}
	assertClosed(accepted.connection)

	resumeSpec := spec.SavedThreadResume
	resumeSpec.NativeThreadID = native
	reopenedRow := assertMountedThreadReopenAfterClose(t, handler, ownerToken, threadPath, fake, resumeSpec, completedSequence+2, afterSnapshot)
	if reopenedRow["title"] != wantEdited["title"] || !reflect.DeepEqual(reopenedRow["meta"], wantEdited["meta"]) || reopenedRow["title_auto"] != nil {
		t.Fatalf("ordinary Reopen did not retain the saved title and metadata: %#v", reopenedRow)
	}
	assertClosed(accepted.connection)

	for _, control := range []struct {
		name, key string
		skipAdmit bool
	}{
		{"missing trusted admission", "fixture-no-admission", true},
		{"missing native key", "", false},
	} {
		failed, denied := begin(control.key, control.skipAdmit)
		candidate := awaitMountedThreadCreate(t, failed.spec, control.name+" entry")
		if !control.skipAdmit {
			if err := awaitMountedThreadCreate(t, failed.admitted, control.name+" admission"); err != nil {
				t.Fatal(err)
			}
		}
		releaseMountedThreadCreate(failed)
		rejected := awaitMountedThreadCreate(t, denied, control.name+" rejection")
		if rejected.Code < http.StatusBadRequest {
			t.Fatalf("%s returned HTTP %d: %s", control.name, rejected.Code, rejected.Body.String())
		}
		assertAbsent(candidate.ID)
		assertClosed(failed.connection)
	}

	const retryNative = "fixture-close-retry-native-key"
	retrying, retryResponse := begin(retryNative, false)
	retrySpec := awaitMountedThreadCreate(t, retrying.spec, "Create entry for close retry")
	if err := awaitMountedThreadCreate(t, retrying.admitted, "Create admission for close retry"); err != nil {
		t.Fatal(err)
	}
	releaseMountedThreadCreate(retrying)
	retryCreated := awaitMountedThreadCreate(t, retryResponse, "Create response for close retry")
	status(t, retryCreated, http.StatusCreated)
	if row := jsonBody(t, retryCreated); row["id"] != retrySpec.ID || row["native_thread_id"] != retryNative || row["last_sequence"] != float64(2) {
		t.Fatalf("retry fixture did not start from its own ready generation: %#v", row)
	}
	assertMountedThreadCloseRetry(t, handler, ownerToken, global+"/"+retrySpec.ID, retrySpec.ID, retryNative, retrying.connection)

	revoked, denied := begin("fixture-revoked-native-key", false)
	candidate := awaitMountedThreadCreate(t, revoked.spec, "entry before role downgrade")
	if err := awaitMountedThreadCreate(t, revoked.admitted, "admission before role downgrade"); err != nil {
		t.Fatal(err)
	}
	if err := workspaceRepo.SetMember(ctx, workspace.ID, owner.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	releaseMountedThreadCreate(revoked)
	status(t, awaitMountedThreadCreate(t, denied, "role-change refusal"), http.StatusForbidden)
	assertAbsent(candidate.ID)
	assertClosed(revoked.connection)
	if fake.creates.Load() != 5 || fake.resumes.Load() != 1 || accepted.connection.prompts.Load() != 1 {
		t.Fatalf("unexpected provider calls: Create %d Resume %d Start %d",
			fake.creates.Load(), fake.resumes.Load(), accepted.connection.prompts.Load())
	}
}

func assertMountedPassiveThreadEditDenied(t *testing.T, store *state.Store, handler http.Handler, token, owner, workspace, cwd, edit string) {
	t.Helper()
	const id = "fixture-detached-closed-thread"
	const stamp = "2026-12-06T00:00:00Z"
	ctx := context.Background()
	// This row is readable in the passive inventory but has no Go generation.
	if _, err := store.Writer.ExecContext(ctx, `INSERT INTO agent_runtime_sessions
		(id,workspace_id,provider,title,cwd,native_thread_id,closed,created_by,created_at,last_active_at)
		VALUES (?,?,'codex','Detached saved thread',?,'fixture-detached-native-key',1,?,?,?)`, id, workspace, cwd, owner, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	const path = "/api/v1/runtime-sessions/" + id
	before := call(t, handler, http.MethodGet, path, "", token, nil)
	status(t, before, http.StatusOK)
	denied := call(t, handler, http.MethodPatch, path, edit, token, nil)
	status(t, denied, http.StatusConflict)
	if !strings.Contains(denied.Body.String(), "thread metadata is read only") {
		t.Fatalf("detached saved row did not hit the read-only guard: %s", denied.Body.String())
	}
	after := call(t, handler, http.MethodGet, path, "", token, nil)
	status(t, after, http.StatusOK)
	if before.Body.String() != after.Body.String() {
		t.Fatalf("refused PATCH changed the detached saved row: %s", after.Body.String())
	}
	if _, err := store.Writer.ExecContext(ctx, `DELETE FROM agent_runtime_sessions WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
}

func assertMountedThreadReopenAfterClose(t *testing.T, handler http.Handler, token, path string,
	fake *mountedThreadCreateProvider, saved SavedThreadResume, closedSequence float64, previous map[string]any) map[string]any {
	t.Helper()
	beforeCreates := fake.creates.Load()
	connection := &mountedReopenedThreadConnection{mountedThreadCreateConnection: &mountedThreadCreateConnection{
		key: saved.NativeThreadID, closed: make(chan struct{}),
	}}
	fake.reopens <- mountedThreadResumeAttempt{expected: saved, connection: connection}
	opened := call(t, handler, http.MethodPost, path+"/reopen", "", token, nil)
	status(t, opened, http.StatusOK)
	row := jsonBody(t, opened)
	readySequence := closedSequence + 1
	if row["id"] != saved.ID || row["native_thread_id"] != saved.NativeThreadID || row["created_by"] != saved.Owner ||
		row["workspace_id"] != saved.Workspace || row["provider"] != saved.Provider || row["cwd"] != saved.CWD ||
		row["model"] != saved.Model || row["effort"] != saved.Effort || row["access_mode"] != saved.AccessMode ||
		row["status"] != "idle" || row["last_sequence"] != readySequence || fake.resumes.Load() != 1 || fake.creates.Load() != beforeCreates {
		t.Fatalf("Reopen did not resume the same saved thread and routing: %#v", row)
	}
	ready := call(t, handler, http.MethodGet, fmt.Sprintf("%s/events?after_sequence=%.0f", path, closedSequence), "", token, nil)
	status(t, ready, http.StatusOK)
	replay := jsonBody(t, ready)
	events, _ := replay["events"].([]any)
	if replay["kind"] != "events" || replay["last_sequence"] != readySequence || len(events) != 1 {
		t.Fatalf("Reopen did not append exactly one Ready event: %s", ready.Body.String())
	}
	event, _ := events[0].(map[string]any)
	provider, _ := event["provider_session"].(map[string]any)
	if event["type"] != "provider_session.updated" || event["session_id"] != saved.ID || event["sequence"] != readySequence || provider["status"] != "ready" {
		t.Fatalf("wrong saved Ready event on Reopen: %#v", event)
	}
	historyPath := path + "/events?after_sequence=0"
	history := call(t, handler, http.MethodGet, historyPath, "", token, nil)
	status(t, history, http.StatusOK)
	readyHistory := jsonBody(t, history)
	readySnapshot, _ := readyHistory["snapshot"].(map[string]any)
	if readyHistory["kind"] != "snapshot" || readyHistory["snapshot_sequence"] != readySequence {
		t.Fatalf("Reopen did not preserve snapshot replay: %s", history.Body.String())
	}
	for _, field := range []string{"provider_thread", "turns", "turn_items"} {
		if previous[field] == nil || !reflect.DeepEqual(previous[field], readySnapshot[field]) {
			t.Fatalf("Reopen changed saved %s: %s", field, history.Body.String())
		}
	}

	prompt := call(t, handler, http.MethodPost, path+"/prompt", `{"text":"Fixture resumed prompt"}`, token, nil)
	status(t, prompt, http.StatusAccepted)
	admission := jsonBody(t, prompt)
	turnID, _ := admission["turn_id"].(string)
	if turnID == "" || admission["sequence"] != readySequence+1 {
		t.Fatalf("resumed prompt did not start after Ready: %#v", admission)
	}
	assertMountedReopenedHistory(t, handler, token, historyPath, previous, turnID, readySequence)
	if connection.prompts.Load() != 1 || fake.resumes.Load() != 1 || fake.creates.Load() != beforeCreates {
		t.Fatalf("resumed prompt used a different provider generation: Start %d Resume %d Create %d",
			connection.prompts.Load(), fake.resumes.Load(), fake.creates.Load())
	}
	return row
}

func assertMountedReopenedHistory(t *testing.T, handler http.Handler, token, path string,
	previous map[string]any, turnID string, readySequence float64) {
	t.Helper()
	deadline := time.NewTimer(4 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	originalTurns, okTurns := previous["turns"].([]any)
	originalItems, okItems := previous["turn_items"].([]any)
	if !okTurns || len(originalTurns) != 1 || !okItems || len(originalItems) != 2 {
		t.Fatalf("missing original turn or items: %#v", previous)
	}
	originalTurn, _ := originalTurns[0].(map[string]any)
	if originalTurn["id"] == turnID {
		t.Fatal("the resumed prompt reused the original turn ID")
	}
	for {
		response := call(t, handler, http.MethodGet, path, "", token, nil)
		status(t, response, http.StatusOK)
		replay := jsonBody(t, response)
		snapshot, _ := replay["snapshot"].(map[string]any)
		turns, _ := snapshot["turns"].([]any)
		items, _ := snapshot["turn_items"].([]any)
		if len(turns) > 2 || len(items) > 4 {
			t.Fatalf("resumed history duplicated the initial transcript: %s", response.Body.String())
		}
		if len(turns) == 2 {
			newTurn, _ := turns[1].(map[string]any)
			if newTurn["status"] == "completed" {
				seq, ok := replay["snapshot_sequence"].(float64)
				if !ok || seq <= readySequence+1 || newTurn["id"] != turnID || newTurn["ordinal"] != float64(2) ||
					len(items) != 4 || !reflect.DeepEqual(originalTurns, turns[:1]) || !reflect.DeepEqual(originalItems, items[:2]) ||
					!reflect.DeepEqual(previous["provider_thread"], snapshot["provider_thread"]) {
					t.Fatalf("resumed history did not append to the original sequence and item order: %s", response.Body.String())
				}
				userItem, _ := items[2].(map[string]any)
				assistantItem, _ := items[3].(map[string]any)
				if userItem["turn_id"] != turnID || userItem["ordinal"] != float64(3) || userItem["type"] != "user_message" || userItem["text"] != mountedReopenedPrompt ||
					assistantItem["turn_id"] != turnID || assistantItem["ordinal"] != float64(4) || assistantItem["type"] != "assistant_message" || assistantItem["text"] != mountedReopenedReply {
					t.Fatalf("resumed history did not retain the new text and answer: %s", response.Body.String())
				}
				return
			}
		}
		select {
		case <-deadline.C:
			t.Fatalf("timed out waiting for durable resumed history: %s", response.Body.String())
		case <-tick.C:
		}
	}
}

func assertMountedThreadCloseRetry(t *testing.T, handler http.Handler, token, threadPath, id, native string, connection *mountedThreadCreateConnection) {
	t.Helper()
	connection.failNextClose.Store(true)
	closePath := threadPath + "/close"
	first := callMountedThreadClose(t, handler, closePath, token)
	status(t, first, http.StatusConflict)
	if connection.closes.Load() != 1 || connection.confirmedStopped.Load() {
		t.Fatal("transient provider failure was treated as confirmed Close")
	}
	status(t, call(t, handler, http.MethodPost, threadPath+"/reopen", "", token, nil), http.StatusConflict)
	if connection.closes.Load() != 1 || connection.confirmedStopped.Load() {
		t.Fatal("refused Reopen changed ownership of the unsettled connection")
	}
	const afterReady = "/events?after_sequence=2"
	beforeRetry := call(t, handler, http.MethodGet, threadPath+afterReady, "", token, nil)
	status(t, beforeRetry, http.StatusOK)
	before := jsonBody(t, beforeRetry)
	events, ok := before["events"].([]any)
	if before["kind"] != "events" || before["last_sequence"] != float64(2) || !ok || len(events) != 0 {
		t.Fatalf("unconfirmed Close or refused Reopen advanced history: %s", beforeRetry.Body.String())
	}

	second := callMountedThreadClose(t, handler, closePath, token)
	status(t, second, http.StatusOK)
	closed := jsonBody(t, second)
	if closed["id"] != id || closed["native_thread_id"] != native || closed["status"] != "closed" || closed["last_sequence"] != float64(4) {
		t.Fatalf("retry did not preserve and close the original thread: %#v", closed)
	}
	awaitMountedThreadCreate(t, connection.closed, "confirmed retry Close")
	third := callMountedThreadClose(t, handler, closePath, token)
	status(t, third, http.StatusOK)
	if repeated := jsonBody(t, third); !reflect.DeepEqual(repeated, closed) || connection.closes.Load() != 2 || connection.prompts.Load() != 0 {
		t.Fatalf("completed retry changed on idempotent Close: row %#v, closes %d, starts %d",
			repeated, connection.closes.Load(), connection.prompts.Load())
	}
	afterRetry := call(t, handler, http.MethodGet, threadPath+afterReady, "", token, nil)
	status(t, afterRetry, http.StatusOK)
	after := jsonBody(t, afterRetry)
	events, _ = after["events"].([]any)
	if after["kind"] != "events" || after["last_sequence"] != float64(4) || len(events) != 2 {
		t.Fatalf("retry did not append exactly two close events: %s", afterRetry.Body.String())
	}
	stopped, _ := events[0].(map[string]any)
	provider, _ := stopped["provider_session"].(map[string]any)
	finished, _ := events[1].(map[string]any)
	if stopped["type"] != "provider_session.updated" || stopped["sequence"] != float64(3) || stopped["session_id"] != id ||
		provider["status"] != "stopped" || finished["type"] != "session.closed" || finished["sequence"] != float64(4) || finished["session_id"] != id {
		t.Fatalf("retry reordered or duplicated stopped and closed: %s", afterRetry.Body.String())
	}
}

func assertMountedThreadCreateCompleted(t *testing.T, handler http.Handler, token, path string) map[string]any {
	t.Helper()
	deadline := time.NewTimer(4 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		response := call(t, handler, http.MethodGet, path+"/events?after_sequence=0", "", token, nil)
		status(t, response, http.StatusOK)
		var replay struct {
			Snapshot struct {
				Turns []struct {
					Status  string
					Ordinal int
				}
				Items []struct {
					Type, Text string
					Ordinal    int
				} `json:"turn_items"`
			}
		}
		if err := json.Unmarshal(response.Body.Bytes(), &replay); err != nil {
			t.Fatal(err)
		}
		if len(replay.Snapshot.Turns) == 1 && replay.Snapshot.Turns[0].Status == "completed" {
			items := replay.Snapshot.Items
			if replay.Snapshot.Turns[0].Ordinal != 1 || len(items) != 2 ||
				items[0].Type != "user_message" || items[0].Text != mountedCreatePrompt || items[0].Ordinal != 1 ||
				items[1].Type != "assistant_message" || items[1].Text != mountedCreateReply || items[1].Ordinal != 2 {
				t.Fatalf("completed prompt did not retain accepted text, result and ordinals: %s", response.Body.String())
			}
			return jsonBody(t, response)
		}
		select {
		case <-deadline.C:
			t.Fatalf("timed out waiting for a durable completed prompt: %s", response.Body.String())
		case <-tick.C:
		}
	}
}

func callMountedThreadClose(t *testing.T, handler http.Handler, path, token string) *httptest.ResponseRecorder {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	for {
		response := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			response <- call(t, handler, http.MethodPost, path, "", token, func(r *http.Request) {
				*r = *r.WithContext(ctx)
			})
		}()
		var r *httptest.ResponseRecorder
		select {
		case r = <-response:
		case <-ctx.Done():
			t.Fatal("ordinary Close did not respond before the deadline")
		}
		// History can observe the settled transaction just before its owner
		// releases the keyed lock. Retry only that exact transient conflict.
		if r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "changing generation or settling a turn") {
			return r
		}
		select {
		case <-ctx.Done():
			t.Fatal("settled turn did not release its Close lock")
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func assertMountedThreadCreateEvents(t *testing.T, store *state.Store, id, native string) {
	t.Helper()
	rows, err := store.Reader.Query(`SELECT sequence,payload_json FROM agent_runtime_entities
		WHERE session_id=? AND kind=? AND sequence>0 ORDER BY sequence`, id, continuationEventKind)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var count int
	for rows.Next() {
		count++
		var seq int
		var raw string
		if err := rows.Scan(&seq, &raw); err != nil {
			t.Fatal(err)
		}
		var event map[string]any
		if err := json.Unmarshal([]byte(raw), &event); err != nil {
			t.Fatal(err)
		}
		if seq != count || event["sequence"] != float64(count) || event["session_id"] != id {
			t.Fatalf("non-contiguous saved event at %d: %s", count, raw)
		}
		switch count {
		case 1:
			thread, _ := event["provider_thread"].(map[string]any)
			usage, hasUsage := thread["context_usage"]
			if event["type"] != "provider_thread.updated" || thread["native_thread_id"] != native ||
				!hasUsage || usage != nil || event["ts"] == nil || thread["updated_at"] != event["ts"] {
				t.Fatalf("first saved event is not the provider key acknowledgement: %s", raw)
			}
		case 2:
			provider, _ := event["provider_session"].(map[string]any)
			if event["type"] != "provider_session.updated" || provider["status"] != "ready" {
				t.Fatalf("second saved event is not ready: %s", raw)
			}
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if count < 5 {
		t.Fatalf("only %d saved events after a completed first prompt", count)
	}
}

func releaseMountedThreadCreate(attempt *mountedThreadCreateAttempt) {
	select {
	case attempt.release <- struct{}{}:
	default:
	}
}

func awaitMountedThreadCreate[T any](t *testing.T, channel <-chan T, phase string) T {
	t.Helper()
	select {
	case value := <-channel:
		return value
	case <-time.After(4 * time.Second):
		t.Fatalf("timed out waiting for %s", phase)
		var zero T
		return zero
	}
}
