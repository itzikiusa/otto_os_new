package workflows

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"otto/internal/channelmodel"
	"otto/internal/channelsrepo"
	"otto/internal/orderedjson"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWorkflowLoopActualProgressIncludesSourceIterationAndCheckpointHandoffs(t *testing.T) {
	s, store, _, dir := workflowService(t)
	ctx := context.Background()
	var mu sync.Mutex
	lines := []string{}
	files := 0
	credentials, _ := workflowActualChannels(t, s, store, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slack/chat.postMessage" {
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			lines = append(lines, body["text"].(string))
			mu.Unlock()
			io.WriteString(w, `{"ok":true,"ts":"1"}`)
			return
		}
		if r.URL.Path == "/slack/files.getUploadURLExternal" {
			mu.Lock()
			files++
			mu.Unlock()
			io.WriteString(w, `{"ok":false,"error":"private upload refusal"}`)
			return
		}
		t.Error(r.URL.Path)
		w.WriteHeader(404)
	})
	if e := credentials.Put("chan-bot-w-slack", "private"); e != nil {
		t.Fatal(e)
	}
	if e := s.o.Channels.Integrations.Upsert(ctx, channelsrepo.IntegrationInput{WorkspaceID: "w", Channel: channelmodel.Slack}); e != nil {
		t.Fatal(e)
	}
	wf, e := store.Create(ctx, "w", "Loop", "", "", Graph{Nodes: []Node{{ID: "l", Kind: "loop", Params: json.RawMessage(`{"max_iterations":2,"steps":[{"kind":"budget_gate","name":"Budget","params":{"provider":"claude"}},{"kind":"log","name":"Quiet"}]}`)}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	row, e := store.CreateRun(ctx, wf.ID, "w", nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	pump := newWorkflowProgress(s.ctx, s.o.Channels, &WorkflowChatTarget{WorkspaceID: "w", Channel: channelmodel.Slack, Chat: "C"})
	defer pump.Close()
	active := newActiveBudget(ctx, s.o.Clock, time.Hour)
	defer active.close()
	active.progress = pump
	s.mu.Lock()
	s.budgets[row.ID] = active
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.budgets, row.ID); s.mu.Unlock() }()
	out, _, e := s.executeLoop(active.ctx, row.ID, wf.Graph.Nodes[0], json.RawMessage(`{}`), CreateRunContext(dir, row.ID), 1)
	if e != nil {
		t.Fatal(e)
	}
	pump.Close()
	v, e := orderedjson.Decode(out)
	if e != nil {
		t.Fatal(e)
	}
	if raw, _ := orderedjson.Marshal(v); !strings.Contains(string(raw), `"iterations":2`) {
		t.Fatal(string(raw))
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{"🔁 *Iteration 1/2*", "› ▶ Budget started", "› ✅ Budget done", "🔁 *Iteration 2/2*", "› ▶ Budget started", "› ✅ Budget done"}
	if strings.Join(lines, "|") != strings.Join(want, "|") || files != 2 {
		t.Fatal(lines, files)
	}
}
