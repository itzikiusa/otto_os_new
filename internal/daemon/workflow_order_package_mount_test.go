package daemon

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"otto/internal/chronotime"
	"otto/internal/events"
	"otto/internal/spa"
	"otto/internal/telemetry"
	"otto/internal/workflows"
	"otto/internal/workspaces"
)

const mountedWorkflowOrderGraph = `{"nodes":[{"id":"join","kind":"log"},{"id":"source","kind":"manual_trigger"},{"id":"right","kind":"log"},{"id":"left","kind":"log"}],"edges":[{"id":"a","source":"source","target":"left"},{"id":"b","source":"source","target":"right"},{"id":"c","source":"left","target":"join"},{"id":"d","source":"right","target":"join"}]}`

func TestIntegratedInstalledWorkflowTriggerGraphOrder(t *testing.T) {
	activation := os.Getenv("OTTO_TEST_WORKFLOW_REPLAY_ACTIVATION")
	if activation == "" {
		t.Skip("requires the exact private Workflows and Threads packages")
	}
	if !filepath.IsAbs(activation) {
		t.Fatal("activation path must be absolute")
	}
	packages := spa.NewFirstPartyPluginUI(activation)
	for slug, digest := range map[string]string{
		"workflows": "8b91907277e66f17c240f8edfb1c1dad9ae09700a6f7a90d3d9e888872b4d3cc",
		"threads":   "ea5c0f9f938869049695b36de9e75ccd0075d0e35675a27ebf0dc9945915ddbd",
	} {
		pkg, ok := packages.ResolveActive(slug)
		if !ok || pkg.Version != "v0.9.6-rc.1" || pkg.Worker.SHA256 != digest {
			t.Fatalf("wrong %s executable", slug)
		}
	}

	t.Run("stable proof", func(t *testing.T) {
		indexed := indexedWorkflowGraph{NodeCount: 4, Edges: [][2]int{{1, 3}, {1, 2}, {3, 0}, {2, 0}}}
		for _, fixture := range []struct {
			reply string
			valid bool
		}{
			{`{"version":1,"output":[1,3,2,0]}`, true},
			{`{"version":1,"output":[1,2,3,0]}`, false},
			{`{"version":1,"output":[1,3,0,2]}`, false},
			{`{"version":1,"output":[1,3,2,null]}`, false},
			{`{"version":1,"output":[1,3,2,2]}`, false},
		} {
			if _, ok := indexed.verifiedOrder([]byte(fixture.reply + "\n")); ok != fixture.valid {
				t.Fatalf("unexpected verification for %s", fixture.reply)
			}
		}
	})

	for _, arm := range []struct {
		name, activation string
		workerCalls      int
	}{{"native", "", 0}, {"installed", activation, 1}} {
		t.Run(arm.name, func(t *testing.T) {
			parent := telemetry.NewSpanRecord("fixture.workflow.triggers", "workflows", 0)
			sink := &triggerOrderTrace{}
			ctx := telemetry.Scope(context.Background(), sink, parent)
			store, err := featureFixtureStore(ctx, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = store.Close() })
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = listener.Close() })
			options := privateFixtureBootOptions(t)
			options.apiOrigin = "http://" + listener.Addr().String()
			if arm.activation != "" {
				options.Environment = append(options.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+arm.activation)
			}
			app, err := newApplication(ctx, store, options)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(app.Close)
			f := &bootFixture{app: app, store: store, options: options}
			owner, token := seedAccount(t, f, "fixture-workflow-trigger-owner", true)
			ws, err := workspaces.New(store).Create(ctx, "Saved trigger", t.TempDir(), owner.ID)
			if err != nil {
				t.Fatal(err)
			}
			wf := mountedWorkflowDecode[workflows.Workflow](t, call(t, app.handler, http.MethodPost,
				"/api/v1/workspaces/"+ws.ID+"/workflows", `{"name":"Saved no-send DAG","graph":`+mountedWorkflowOrderGraph+`}`, token, nil))
			triggerPath := "/api/v1/workflows/" + wf.ID + "/triggers"
			schedule := mountedWorkflowDecode[workflows.WorkflowTrigger](t, call(t, app.handler, http.MethodPost, triggerPath,
				`{"kind":"schedule","enabled":true,"spec":{"cadence":"cron","expr":"0 9 * * *","timezone":"Asia/Kathmandu"}}`, token, nil))
			status(t, call(t, app.handler, http.MethodPost, triggerPath,
				`{"kind":"event","enabled":true,"spec":{"event_kind":"review_changed"}}`, token, nil), http.StatusOK)
			if _, err := store.Writer.ExecContext(ctx, "UPDATE workflow_triggers SET created_at=?,armed_at=? WHERE id=?",
				"2025-12-01T03:00:00Z", "2025-12-01T03:00:00Z", schedule.ID); err != nil {
				t.Fatal(err)
			}
			runtime, err := workflows.NewTriggerRuntime(ctx, app.workflows.service, workflows.TriggerRuntimeOptions{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(runtime.Close)
			sub := app.eventBus.Subscribe()
			t.Cleanup(sub.Close)
			tick := func(value string) {
				t.Helper()
				now, err := chronotime.ParseRFC3339(value)
				if err != nil {
					t.Fatal(err)
				}
				if err = runtime.TickSchedules(ctx, now); err != nil {
					t.Fatal(err)
				}
			}
			readRuns := func(count int) []workflows.WorkflowRun {
				t.Helper()
				runs := mountedWorkflowDecode[[]workflows.WorkflowRun](t, call(t, app.handler, http.MethodGet,
					"/api/v1/workflows/"+wf.ID+"/runs", "", token, nil))
				if len(runs) != count {
					t.Fatalf("got %d runs, want %d", len(runs), count)
				}
				return runs
			}
			tick("2025-12-01T03:14:59Z")
			readRuns(0)
			tick("2025-12-01T03:15:00Z")
			scheduled := readRuns(1)[0]
			assertMountedTriggerOrder(t, ctx, f, sub, scheduled.ID, "schedule")
			tick("2025-12-01T03:15:00Z")
			readRuns(1)
			if err := runtime.HandleEvent(ctx, events.ReviewChanged{WorkspaceID: "other-workspace"}); err != nil {
				t.Fatal(err)
			}
			readRuns(1)
			if err := runtime.HandleEvent(ctx, events.ReviewChanged{WorkspaceID: ws.ID}); err != nil {
				t.Fatal(err)
			}
			var eventID string
			for _, run := range readRuns(2) {
				if run.ID != scheduled.ID {
					eventID = run.ID
				}
			}
			if eventID == "" {
				t.Fatal("matching event did not admit a distinct run")
			}
			assertMountedTriggerOrder(t, ctx, f, sub, eventID, "event")
			if got := sink.calls(parent); got != arm.workerCalls {
				t.Fatalf("accepted Workflows graph worker calls = %d, want %d", got, arm.workerCalls)
			}
		})
	}
}

func assertMountedTriggerOrder(t *testing.T, ctx context.Context, f *bootFixture, sub *events.Subscription, id, trigger string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var completed []string
	for {
		ev, err := sub.Recv(ctx)
		if err != nil {
			t.Fatal(err)
		}
		update, ok := ev.(events.WorkflowRunUpdated)
		if !ok || update.RunID != id {
			continue
		}
		if update.Status == "success" {
			break
		}
		if update.Node != nil && update.NodeID != nil {
			node, err := workflows.ParseNodeRunState(*update.Node)
			if err != nil {
				t.Fatal(err)
			}
			if node.Status == workflows.NodeSuccess {
				completed = append(completed, *update.NodeID)
			}
		}
	}
	if !reflect.DeepEqual(completed, []string{"source", "left", "right", "join"}) {
		t.Fatalf("saved execution order = %v", completed)
	}
	run, err := workflows.NewStore(f.store).GetRun(ctx, id)
	if err != nil || run.Status != workflows.RunSuccess || run.WorkflowVersion == nil || *run.WorkflowVersion != 1 || len(run.Nodes) != len(completed) {
		t.Fatalf("wrong durable triggered run: %v %v", run, err)
	}
	var input map[string]any
	if err := json.Unmarshal(run.Input, &input); err != nil || input["trigger"] != trigger || input["result_chat"] != nil || input["result_webhook"] != nil {
		t.Fatalf("wrong fixture trigger input: %s", run.Input)
	}
}

type triggerOrderTrace struct {
	mu    sync.Mutex
	spans []telemetry.SpanRecord
}

func (*triggerOrderTrace) Enabled() bool { return true }
func (s *triggerOrderTrace) Record(span telemetry.SpanRecord) {
	if span.Name == workflowGraphOrderOperation {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.spans = append(s.spans, span)
	}
}
func (s *triggerOrderTrace) calls(parent telemetry.SpanRecord) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, span := range s.spans {
		if span.Status != "ok" || span.TraceID != parent.TraceID || len(span.Attributes) != 0 {
			return -1
		}
	}
	return len(s.spans)
}
