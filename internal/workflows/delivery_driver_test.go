package workflows

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/channelmodel"
	"otto/internal/channels"
	"otto/internal/channelsrepo"
	"otto/internal/events"
	"otto/internal/proof"
	"otto/internal/secrets"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWorkflowDeliveryDriverDrainsBeforeCASAndEmitsAfterActualResult(t *testing.T) {
	s, store, sub, _ := workflowService(t)
	ctx := context.Background()
	entered := make(chan struct{})
	release := make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	var mu sync.Mutex
	sequence := []string{}
	var base, workflowID string
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/slack/chat.postMessage":
			var body map[string]any
			if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
				t.Error(e)
			}
			text, _ := body["text"].(string)
			mu.Lock()
			first := len(sequence) == 0
			sequence = append(sequence, text)
			mu.Unlock()
			if first {
				close(entered)
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
			}
			if strings.Contains(text, "— success") {
				runs, e := store.ListRuns(ctx, workflowID)
				if e != nil || len(runs) != 1 || runs[0].Status != RunSuccess || runs[0].ProofPackID == nil {
					t.Error("final delivery before actual terminal/proof link", runs, e)
				}
				for {
					event, e := sub.TryRecv()
					if e != nil {
						break
					}
					if updated, ok := event.(events.WorkflowRunUpdated); ok && updated.Status == "success" {
						t.Error("terminal event preceded actual result response")
					}
				}
			}
			io.WriteString(w, `{"ok":true,"ts":"1"}`)
		case "/slack/files.getUploadURLExternal":
			r.ParseForm()
			name := r.Form.Get("filename")
			mu.Lock()
			sequence = append(sequence, "file:"+name)
			mu.Unlock()
			json.NewEncoder(w).Encode(map[string]any{"ok": true, "file_id": "F", "upload_url": base + "/upload"})
		case "/upload":
			io.Copy(io.Discard, r.Body)
			w.WriteHeader(200)
		case "/slack/files.completeUploadExternal":
			io.Copy(io.Discard, r.Body)
			io.WriteString(w, `{"ok":true}`)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
		peer.Close()
	}()
	base = peer.URL
	credentials := secrets.NewFileStore(t.TempDir())
	s.o.Channels = &WorkflowChannelHost{Integrations: channelsrepo.NewIntegrationsRepo(store.db), Secrets: credentials, Transports: channels.NewTransports(channels.TransportOptions{SlackAPIBase: base + "/slack"})}
	if e := credentials.Put("chan-bot-w-slack", "private"); e != nil {
		t.Fatal(e)
	}
	if e := s.o.Channels.Integrations.Upsert(ctx, channelsrepo.IntegrationInput{WorkspaceID: "w", Channel: channelmodel.Slack, Enabled: true}); e != nil {
		t.Fatal(e)
	}
	authority, e := proof.New(proof.Options{Store: store.db, Events: s.o.Events})
	if e != nil {
		t.Fatal(e)
	}
	s.o.Proof = authority
	wf, e := store.Create(ctx, "w", "Thread run", "", "", Graph{Nodes: []Node{{ID: "start", Kind: "manual_trigger"}, {ID: "budget", Kind: "budget_gate", Name: "Budget", Params: json.RawMessage(`{"provider":"claude"}`)}, {ID: "end", Kind: "log"}}, Edges: []Edge{{ID: "a", Source: "start", Target: "budget"}, {ID: "b", Source: "budget", Target: "end"}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	workflowID = wf.ID
	run, e := s.Start(ctx, StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", Input: json.RawMessage(`{"channel":"slack","chat":"C"}`)})
	if e != nil {
		t.Fatal(e)
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("actual driver never opened source progress")
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		row, e := store.GetRun(ctx, run.ID)
		if e != nil {
			t.Fatal(e)
		}
		done := len(row.Nodes) == 3
		for _, n := range row.Nodes {
			done = done && n.Status == NodeSuccess
		}
		if done {
			if row.Status != RunRunning {
				t.Fatal("terminal CAS happened before blocked pump drained", row.Status)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("progress send blocked actual node execution")
		}
		time.Sleep(time.Millisecond)
	}
	close(release)
	awaitOwnedExit(t, s, run.ID)
	final, e := store.GetRun(ctx, run.ID)
	if e != nil || final.Status != RunSuccess || final.ProofPackID == nil {
		t.Fatal(final, e)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(sequence) != 6 || !strings.Contains(sequence[0], "started — 3 step(s)") || sequence[1] != "▶ *Budget* started" || !strings.HasPrefix(sequence[2], "✅ *Budget* done") || !strings.HasPrefix(sequence[3], "file:step2-") || !strings.Contains(sequence[4], "— success") || sequence[5] != "file:summary.md" {
		t.Fatal(sequence)
	}
	found := false
	for {
		v, e := sub.TryRecv()
		if e != nil {
			break
		}
		if u, ok := v.(events.WorkflowRunUpdated); ok && u.RunID == run.ID && u.Status == "success" {
			found = true
		}
	}
	if !found {
		t.Fatal("terminal event missing after result delivery")
	}
}
