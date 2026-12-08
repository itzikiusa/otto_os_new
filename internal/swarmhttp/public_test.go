package swarmhttp

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/swarm"
	"otto/internal/swarmrepo"
	"strings"
	"testing"
)

func TestSwarmPublicExtractionPrecedesSilentTokenGate(t *testing.T) {
	w := httpFixture(t)
	for _, row := range []struct{ path, valid string }{{"board", `{"body":"private"}`}, {"product", `{"body_md":"private"}`}, {"mockup", `{"title":"Private","content":"private"}`}, {"discovery-report", `{"report_md":"private"}`}} {
		for _, bad := range []bool{true, false} {
			body := row.valid
			if bad {
				body = "{"
			}
			r := httptest.NewRequest("POST", "/api/v1/ingest/swarm/"+row.path, strings.NewReader(body))
			r.Header.Set("Content-Type", "application/json")
			out := httptest.NewRecorder()
			w.handler.ServeHTTP(out, r)
			want := 204
			if bad {
				want = 400
			}
			if out.Code != want {
				t.Fatalf("%s malformed=%v status=%d want=%d body=%s", row.path, bad, out.Code, want, out.Body.String())
			}
		}
	}
}
func TestSwarmPublicBoardUsesActualSessionCredentialAndScope(t *testing.T) {
	w := httpFixture(t)
	ctx := context.Background()
	b := w.options.Runtime.Bindings()
	d := decodeResponse[swarm.SwarmDetail](t, w.request(t, "POST", "/api/v1/workspaces/"+w.workspace.ID+"/swarm/swarms", `{"name":"Private ingest team"}`, w.root), 200)
	agent, e := w.repo.CreateAgent(ctx, swarmrepo.NewAgent{SwarmID: d.ID, WorkspaceID: w.workspace.ID, Name: "Private agent", Provider: "claude", CreatedBy: w.root.ID, Skills: json.RawMessage(`[]`)})
	if e != nil {
		t.Fatal(e)
	}
	raw, _ := json.Marshal(map[string]any{"swarm_id": d.ID, "agent_id": agent.ID})
	session, e := sessionsrepo.New(b.Store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: w.workspace.ID, Kind: sessionmodel.Agent, Provider: "claude", Title: "Persisted only; never spawn", CWD: w.workspace.RootPath, CreatedBy: w.root.ID, Meta: raw})
	if e != nil {
		t.Fatal(e)
	}
	token, e := b.Manager.MintIngestToken(session.ID)
	if e != nil {
		t.Fatal(e)
	}
	send := func(token string) {
		r := httptest.NewRequest("POST", "/api/v1/ingest/swarm/board", strings.NewReader(`{"body":"  actual private board text  "}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Otto-Session", session.ID)
		r.Header.Set("X-Otto-Token", token)
		out := httptest.NewRecorder()
		w.handler.ServeHTTP(out, r)
		if out.Code != 204 {
			t.Fatal(out.Code, out.Body.String())
		}
	}
	send("wrong-private-token")
	messages, e := w.repo.ListBoard(ctx, d.ID, nil, nil, 300)
	if e != nil || len(messages) != 0 {
		t.Fatal(messages, e)
	}
	send(token)
	messages, e = w.repo.ListBoard(ctx, d.ID, nil, nil, 300)
	if e != nil || len(messages) != 1 || messages[0].Body != "actual private board text" || messages[0].AuthorAgentID == nil || *messages[0].AuthorAgentID != agent.ID {
		t.Fatal(messages, e)
	}
}
