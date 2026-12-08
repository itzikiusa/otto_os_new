package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/memory"
	"otto/internal/workspaces"
	"testing"
)

func TestIntegratedMemoryGovernanceSourceRoutes(t *testing.T) {
	f := integrated(t, nil)
	owner, token := seedAccount(t, f, "governance-root", true)
	ws, e := workspaces.New(f.store).Create(context.Background(), "Governance", t.TempDir(), owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	base := "/api/v1/workspaces/" + ws.ID + "/memory/"
	for _, path := range []string{base + "missing/state", base + "missing/forget", base + "missing/forget/undo", base + "merge", base + "missing/split", base + "import"} {
		status(t, call(t, f.app.handler, "POST", path, "{}", "", nil), 401)
	}
	w := call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws.ID+"/memories", `{"scope":"workspace","kind":"fact","title":"source","body":"governance live","source_kind":"manual"}`, token, nil)
	status(t, w, 200)
	var m memory.Memory
	json.Unmarshal(w.Body.Bytes(), &m)
	status(t, call(t, f.app.handler, "POST", base+m.ID+"/state", `{"state":"suggested"}`, token, nil), 200)
	w = call(t, f.app.handler, "POST", base+m.ID+"/forget", "", token, nil)
	status(t, w, 200)
	var forget memory.ForgetResponse
	json.Unmarshal(w.Body.Bytes(), &forget)
	status(t, call(t, f.app.handler, "POST", base+m.ID+"/forget/undo", `{"undo_token":"`+forget.UndoToken+`"}`, token, nil), 200)
	status(t, call(t, f.app.handler, "POST", base+"merge", `{"ids":[],"title":"x","body":"y"}`, token, nil), 400)
	w = call(t, f.app.handler, "POST", base+m.ID+"/split", `{"parts":[{"title":"a","body":"a new"},{"title":"b","body":"b new"}]}`, token, nil)
	status(t, w, 200)
	var split memory.SplitResponse
	if e = json.Unmarshal(w.Body.Bytes(), &split); e != nil || len(split.Memories) != 2 {
		t.Fatal("actual source split response", w.Body.String(), e)
	}
	payload, e := json.Marshal(memory.MergeRequest{IDs: []string{split.Memories[0].ID, split.Memories[1].ID}, Title: "real mounted merge", Body: "merged through actual app"})
	if e != nil {
		t.Fatal(e)
	}
	w = call(t, f.app.handler, "POST", base+"merge", string(payload), token, nil)
	status(t, w, 200)
	var merged memory.MergeResponse
	if e = json.Unmarshal(w.Body.Bytes(), &merged); e != nil || merged.Memory.ID == "" {
		t.Fatal("actual source merge response", w.Body.String(), e)
	}
	persisted, e := f.app.memory.service.Get(context.Background(), ws.ID, merged.Memory.ID)
	if e != nil || persisted.Body != "merged through actual app" {
		t.Fatal("HTTP merge bypassed actual borrowed memory service", persisted, e)
	}
	status(t, call(t, f.app.handler, "POST", base+"import", `{"kind":"custom","content":"Governed rules"}`, token, nil), 200)
	v, e := f.app.memory.service.Get(context.Background(), ws.ID, m.ID)
	if e != nil || v.State != "contradicted" {
		t.Fatal("HTTP diverged from shared Memory owner", v, e)
	}
	w = call(t, f.app.handler, "PURGE", base+"import", "", token, nil)
	status(t, w, 405)
	if w.Header().Get("Allow") != "POST" {
		t.Fatal("source method contract", w.Header())
	}
}
