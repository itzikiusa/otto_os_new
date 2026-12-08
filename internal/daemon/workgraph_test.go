package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/auth"
	"otto/internal/automation"
	"otto/internal/meta"
	"otto/internal/workgraph"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type workgraphHostFixture struct {
	base    *reviewHostFixture
	options workgraphHostOptions
	runtime *workgraphRuntime
	handler http.Handler
}

func workgraphHostParents(t *testing.T) (*reviewHostFixture, workgraphHostOptions) {
	t.Helper()
	f := newReviewHostFixture(t)
	transcripts, e := composeTranscripts(f.ctx, f.store, f.tokens, f.policy, f.manager, f.bus, BootOptions{Home: func() (string, bool) { return f.opts.Home, true }, ProviderHost: meta.Host{LookupEnv: func(name string) (string, bool) {
		if name == "OTTO_E2E" {
			return "1", true
		}
		return "", false
	}}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(transcripts.Close)
	workflows, e := composeWorkflows(f.ctx, f.store, f.tokens, f.policy, f.manager, f.providers, f.bus, f.options.Usage, workflowHostOptions{Home: f.opts.Home, APIOrigin: f.opts.APIOrigin, Git: f.options.Git, GitOptions: f.options.GitOptions})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(workflows.Close)
	zero := uint64(0)
	return f, workgraphHostOptions{Transcripts: transcripts, Usage: f.options.Usage, Workflows: workflows, Review: f.owner, ReconcileSeconds: &zero}
}
func newWorkgraphHostFixture(t *testing.T) *workgraphHostFixture {
	t.Helper()
	f, o := workgraphHostParents(t)
	r, e := composeWorkgraph(f.ctx, f.store, f.tokens, f.policy, f.bus, o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(r.Close)
	h := dispatchWorkgraph(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), r)
	return &workgraphHostFixture{f, o, r, h}
}
func TestWorkgraphHostActualWholeParentRoutesAndBorrowedGraphLifetime(t *testing.T) {
	f := newWorkgraphHostFixture(t)
	ctx := context.Background()
	ws := f.base.session.WorkspaceID
	if f.runtime.graph != f.options.Transcripts.graph || f.runtime.mirror != f.options.Transcripts.mirror || f.runtime.projector == nil {
		t.Fatal("duplicated graph/mirror or missing whole projector")
	}
	if f.options.Transcripts.projector.ActiveFor(f.runtime.graph) {
		t.Fatal("old bounded subscriber still active")
	}
	goal, e := automation.NewGoalLoopsRepo(f.base.store).Create(ctx, automation.NewGoalLoop{WorkspaceID: ws, Name: "private actual whole source", RepoPath: t.TempDir(), CreatedBy: f.base.usageHostFixture.owner.ID, Definition: automation.GoalLoopDefinition{Title: "private"}, Limits: automation.DefaultGoalLoopLimits(), Config: automation.DefaultGoalLoopConfig()})
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/workspaces/" + ws + "/workgraph"
	status(t, usageHostRequest(f.handler, "POST", path+"/backfill", "ignored non-JSON body", f.base.token), 200)
	item, e := f.runtime.graph.Repo().FindBySource(ctx, ws, workgraph.KindGoalLoop, goal.ID)
	if e != nil || item == nil {
		t.Fatal("actual whole parent not projected", item, e)
	}
	status(t, usageHostRequest(f.handler, "GET", path+"/summary", "", f.base.token), 200)
	status(t, usageHostRequest(f.handler, "GET", path+"/items/"+item.ID, "", f.base.token), 200)
	head := usageHostRequest(f.handler, "HEAD", path+"/summary", "", f.base.token)
	status(t, head, 200)
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") == "" {
		t.Fatal(head.Header(), head.Body.String())
	}
	explicit := 0
	for _, route := range workgraphRoutes {
		for _, method := range route.methods {
			if method != "HEAD" {
				explicit++
			}
		}
		status(t, usageHostRequest(f.handler, "OPTIONS", strings.ReplaceAll(strings.ReplaceAll(route.path, ":wid", ws), ":id", item.ID), "", f.base.token), 405)
	}
	if len(workgraphRoutes) != 8 || explicit != 9 {
		t.Fatal("source8templates/9explicit bindings", len(workgraphRoutes), explicit)
	}
	status(t, usageHostRequest(f.handler, "GET", path+"/summary/", "", f.base.token), 418)
	f.runtime.Close()
	f.runtime.Close()
	status(t, usageHostRequest(f.handler, "GET", path+"/summary", "", f.base.token), 503)
	head = usageHostRequest(f.handler, "HEAD", path+"/summary", "", f.base.token)
	status(t, head, 503)
	if head.Body.Len() != 0 {
		t.Fatal("late HEAD body")
	}
	if e = f.base.store.Reader.PingContext(ctx); e != nil {
		t.Fatal("closed borrowed state", e)
	}
	if !f.options.Transcripts.mirror.AvailableFor(f.runtime.graph) {
		t.Fatal("closed borrowed mirror")
	}
	if _, e = f.base.manager.Get(ctx, f.base.session.ID); e != nil {
		t.Fatal("closed borrowed manager", e)
	}
}
func TestWorkgraphHostRefusesInvalidAuthoritiesAndValidationMarkerBeforeReplacingSubscriber(t *testing.T) {
	f, o := workgraphHostParents(t)
	compose := func(ctx context.Context, opts workgraphHostOptions) (*workgraphRuntime, error) {
		return composeWorkgraph(ctx, f.store, f.tokens, f.policy, f.bus, opts)
	}
	for _, missing := range []string{"transcripts", "usage", "workflows", "review", "mirror", "graph", "oldprojector"} {
		copy := o
		switch missing {
		case "transcripts":
			copy.Transcripts = nil
		case "usage":
			copy.Usage = nil
		case "workflows":
			copy.Workflows = nil
		case "review":
			copy.Review = nil
		case "mirror":
			v := transcriptRuntime{graph: o.Transcripts.graph, mirror: o.Transcripts.mirror, projector: o.Transcripts.projector}
			v.mirror = nil
			copy.Transcripts = &v
		case "graph":
			v := transcriptRuntime{graph: o.Transcripts.graph, mirror: o.Transcripts.mirror, projector: o.Transcripts.projector}
			v.graph = nil
			copy.Transcripts = &v
		case "oldprojector":
			v := transcriptRuntime{graph: o.Transcripts.graph, mirror: o.Transcripts.mirror, projector: o.Transcripts.projector}
			v.projector = nil
			copy.Transcripts = &v
		}
		if r, e := compose(context.Background(), copy); e == nil {
			r.Close()
			t.Fatal(missing)
		}
	}
	if r, e := compose(nil, o); e == nil {
		r.Close()
		t.Fatal("nil lifetime")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if r, e := compose(canceled, o); e == nil {
		r.Close()
		t.Fatal("canceled lifetime")
	}
	foreign := newNotificationHostFixture(t)
	if r, e := composeWorkgraph(context.Background(), f.store, foreign.tokens, f.policy, f.bus, o); e == nil {
		r.Close()
		t.Fatal("foreign authentication")
	}
	// Same selected store but a different service is not the borrowed mirror's
	// authority. It must fail before stopping the actual bounded subscriber.
	v := transcriptRuntime{graph: o.Transcripts.graph, mirror: o.Transcripts.mirror, projector: o.Transcripts.projector}
	v.graph = workgraph.New(workgraph.NewRepo(f.store), f.bus)
	bad := o
	bad.Transcripts = &v
	if r, e := compose(context.Background(), bad); e == nil {
		r.Close()
		t.Fatal("mismatched mirror/graph")
	}
	if !o.Transcripts.projector.ActiveFor(o.Transcripts.graph) {
		t.Fatal("failed composition stopped old subscriber")
	}
	dir, e := ownedStateDirectory(context.Background(), f.store)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(dir, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte("private validation copy"), 0600); e != nil {
		t.Fatal(e)
	}
	if r, e := compose(context.Background(), o); e == nil {
		r.Close()
		t.Fatal("adopted validation snapshot")
	}
	if !o.Transcripts.projector.ActiveFor(o.Transcripts.graph) {
		t.Fatal("marker refusal replaced old subscriber")
	}
}
func TestWorkgraphHostCloseInterruptsAndJoinsOriginalResponseWriter(t *testing.T) {
	for _, caller := range []bool{false, true} {
		t.Run(map[bool]string{false: "owner", true: "caller"}[caller], func(t *testing.T) {
			f := newWorkgraphHostFixture(t)
			writer := &reviewProofBlockedWriter{header: make(http.Header), entered: make(chan struct{}), release: make(chan struct{})}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			req := httptest.NewRequest("GET", "/api/v1/workspaces/"+f.base.session.WorkspaceID+"/workgraph/summary", nil).WithContext(ctx)
			req.Header.Set("Authorization", "Bearer "+f.base.token)
			handled := make(chan struct{})
			go func() { defer close(handled); f.handler.ServeHTTP(writer, req) }()
			defer func() { _ = writer.SetWriteDeadline(time.Now()); <-handled }()
			select {
			case <-writer.entered:
			case <-time.After(time.Second):
				t.Fatal("actual selected list never wrote")
			}
			if caller {
				cancel()
			}
			closed := make(chan struct{})
			go func() { f.runtime.Close(); close(closed) }()
			select {
			case <-closed:
			case <-time.After(time.Second):
				_ = writer.SetWriteDeadline(time.Now())
				<-closed
				t.Fatal("Close failed original response interruption/join")
			}
			select {
			case <-handled:
			default:
				t.Fatal("handler survived Close")
			}
		})
	}
}
func TestWorkgraphHostCloseJoinsAcceptedOriginalBodyAndRefusesLateOwnership(t *testing.T) {
	for _, caller := range []bool{false, true} {
		t.Run(map[bool]string{false: "owner", true: "caller"}[caller], func(t *testing.T) {
			f := newWorkgraphHostFixture(t)
			body := &automationBlockedBody{entered: make(chan struct{}), closed: make(chan struct{}), release: make(chan struct{}), readDone: make(chan struct{})}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			request := httptest.NewRequest("PATCH", "/api/v1/workspaces/"+f.base.session.WorkspaceID+"/workgraph/items/private", body).WithContext(ctx)
			request.Header.Set("Authorization", "Bearer "+f.base.token)
			request.Header.Set("Content-Type", "application/json")
			handled := make(chan struct{})
			go func() { defer close(handled); f.handler.ServeHTTP(httptest.NewRecorder(), request) }()
			select {
			case <-body.entered:
			case <-time.After(time.Second):
				close(body.release)
				t.Fatal("actual extractor never read")
			}
			if caller {
				cancel()
			}
			closed := make(chan struct{})
			go func() { f.runtime.Close(); close(closed) }()
			select {
			case <-body.closed:
			case <-time.After(time.Second):
				close(body.release)
				t.Fatal("original body not interrupted")
			}
			select {
			case <-closed:
				close(body.release)
				t.Fatal("Close did not join original Close callback")
			default:
			}
			close(body.release)
			select {
			case <-handled:
			case <-time.After(time.Second):
				t.Fatal("body handler outlived cancellation")
			}
			select {
			case <-closed:
			case <-time.After(time.Second):
				t.Fatal("Close did not join handler")
			}
			late := &automationUntouchedBody{}
			request = httptest.NewRequest("PATCH", "/api/v1/workspaces/"+f.base.session.WorkspaceID+"/workgraph/items/private", late)
			f.handler.ServeHTTP(httptest.NewRecorder(), request)
			if late.reads != 0 || late.closes != 0 {
				t.Fatal("refused caller transport ownership", late)
			}
		})
	}
}

func TestWorkgraphHostActualCredentialsBeforeExtraction(t *testing.T) {
	f := newWorkgraphHostFixture(t)
	ctx := context.Background()
	managed, _, e := f.base.tokens.IssueSessionAPIToken(ctx, f.base.ownerID(), f.base.session.ID)
	if e != nil {
		t.Fatal(e)
	}
	_, e = f.base.store.Writer.ExecContext(ctx, `UPDATE sessions SET meta_json='{"read_only":true}' WHERE id=?`, f.base.session.ID)
	if e != nil {
		t.Fatal(e)
	}
	mcp, e := f.base.tokens.IssueMCPToken(ctx, f.base.ownerID(), nil)
	if e != nil {
		t.Fatal(e)
	}
	share, _, e := f.base.tokens.IssueShareToken(ctx, f.base.ownerID(), f.base.session.ID, auth.Viewer, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	base := "/api/v1/workspaces/" + f.base.session.WorkspaceID + "/workgraph"
	for _, tc := range []struct{ method, path, token, want string }{
		{"POST", base + "/backfill", managed, "read-only"},
		{"POST", base + "/approvals/missing/decide", managed, "cannot administer Otto"},
		{"GET", base + "/summary", mcp, "mcp-restricted token"},
		{"GET", base + "/summary", share, "share token is scoped"},
	} {
		w := usageHostRequest(f.handler, tc.method, tc.path, "{invalid", tc.token)
		if w.Code != 403 || !strings.Contains(w.Body.String(), tc.want) {
			t.Fatal(tc.path, w.Code, w.Body.String())
		}
	}
}
