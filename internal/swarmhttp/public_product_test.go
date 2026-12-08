package swarmhttp

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"otto/internal/channelmodel"
	"otto/internal/channelsrepo"
	"otto/internal/productrepo"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/swarm"
	"otto/internal/swarmrepo"
	"otto/internal/transcript"
	"strings"
	"testing"
)

type ingestWorld struct {
	world                             httpWorld
	sid, token, swarm, project, agent string
}

func privateIngest(t *testing.T) ingestWorld {
	t.Helper()
	w := httpFixture(t)
	ctx := context.Background()
	b := w.options.Runtime.Bindings()
	team := decodeResponse[swarm.SwarmDetail](t, w.request(t, "POST", "/api/v1/workspaces/"+w.workspace.ID+"/swarm/swarms", `{"name":"Private product swarm"}`, w.root), 200)
	agent, e := w.repo.CreateAgent(ctx, swarmrepo.NewAgent{SwarmID: team.ID, WorkspaceID: w.workspace.ID, Name: "Private author", Title: "Designer", Provider: "claude", CreatedBy: w.root.ID, Skills: json.RawMessage(`[]`)})
	if e != nil {
		t.Fatal(e)
	}
	goal := "# Private project epic\nMore details"
	project, e := w.repo.CreateProject(ctx, swarmrepo.NewProject{SwarmID: team.ID, WorkspaceID: w.workspace.ID, Name: "Private project", GoalMD: &goal, CreatedBy: w.root.ID})
	if e != nil {
		t.Fatal(e)
	}
	raw, _ := json.Marshal(map[string]string{"swarm_id": team.ID, "project_id": project.ID, "agent_id": agent.ID})
	s, e := sessionsrepo.New(b.Store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: w.workspace.ID, Kind: sessionmodel.Agent, Provider: "claude", Title: "Ingest persisted only", CWD: w.workspace.RootPath, CreatedBy: w.root.ID, Meta: raw})
	if e != nil {
		t.Fatal(e)
	}
	token, e := b.Manager.MintIngestToken(s.ID)
	if e != nil {
		t.Fatal(e)
	}
	return ingestWorld{w, s.ID, token, team.ID, project.ID, agent.ID}
}
func (f ingestWorld) post(t *testing.T, path string, v any, status int) {
	t.Helper()
	raw, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	r := httptest.NewRequest("POST", "/api/v1/ingest/swarm/"+path, strings.NewReader(string(raw)))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Otto-Session", f.sid)
	r.Header.Set("X-Otto-Token", f.token)
	out := httptest.NewRecorder()
	f.world.handler.ServeHTTP(out, r)
	if out.Code != status {
		t.Fatal(path, out.Code, out.Body.String())
	}
}
func TestSwarmIngestProductDedupeMockupAndDiscoveryAreActual(t *testing.T) {
	f := privateIngest(t)
	ctx := context.Background()
	b := f.world.options.Runtime.Bindings()
	f.post(t, "product", map[string]any{"title": " Tier ladder screens. ", "body_md": " First actual draft "}, 204)
	project, e := f.world.repo.GetProject(ctx, f.project)
	if e != nil || project.StoryID == nil {
		t.Fatal(project, e)
	}
	epic, e := b.Products.GetStory(ctx, *project.StoryID)
	if e != nil || epic.Title != "Private project epic" || epic.TreeKind != "epic" {
		t.Fatal(epic, e)
	}
	children, e := b.Products.GetChildren(ctx, epic.ID)
	if e != nil || len(children) != 1 || children[0].Folder != "Designer" {
		t.Fatal(children, e)
	}
	child := children[0].ID
	f.post(t, "product", map[string]any{"title": "tier   ladder screens!", "body_md": "Second actual draft"}, 204)
	children, e = b.Products.GetChildren(ctx, epic.ID)
	if e != nil || len(children) != 1 || children[0].ID != child {
		t.Fatal("dedupe changed actual story identity", children, e)
	}
	versions, e := b.Products.ListVersions(ctx, child)
	if e != nil || len(versions) != 2 {
		t.Fatal(versions, e)
	}
	found := false
	for _, v := range versions {
		if v.Kind == "suggested" {
			selected, e := b.Products.GetVersion(ctx, v.ID)
			if e != nil {
				t.Fatal(e)
			}
			if selected.BodyMD == "Second actual draft" {
				found = true
			}
		}
	}
	if !found {
		t.Fatal(versions)
	}
	f.post(t, "mockup", map[string]any{"title": "Private screen", "content": "<main>private fixture</main>"}, 204)
	attachments, e := b.Products.ListAttachmentsForStory(ctx, epic.ID)
	if e != nil || len(attachments) != 1 {
		t.Fatal(attachments, e)
	}
	a := attachments[0]
	raw, e := os.ReadFile(transcript.JoinPath(b.DataDir, a.StoragePath))
	if e != nil || string(raw) != "<main>private fixture</main>" || a.Mime != "text/html" || a.Kind != "mockup" || a.SizeBytes != int64(len(raw)) {
		t.Fatal(a, string(raw), e)
	}
	f.post(t, "mockup", map[string]any{"title": "Refused", "format": "svg", "content": "private"}, 400)
	f.post(t, "mockup", map[string]any{"title": "Refused", "format": "scene3d", "content": "{}"}, 400)
	attachments, e = b.Products.ListAttachmentsForStory(ctx, epic.ID)
	if e != nil || len(attachments) != 1 {
		t.Fatal(attachments, e)
	}
	run, e := b.Products.CreateDiscoveryRun(ctx, productrepo.NewDiscoveryRun{StoryID: epic.ID, WorkspaceID: f.world.workspace.ID, SwarmID: f.swarm, ProjectID: f.project, BriefMD: "Private brief", CreatedBy: f.world.root.ID})
	if e != nil {
		t.Fatal(e)
	}
	f.post(t, "discovery-report", map[string]any{"report_md": "  actual private report  "}, 204)
	selected, e := b.Products.GetDiscoveryRun(ctx, run.ID)
	if e != nil || selected == nil || selected.ReportMD == nil || *selected.ReportMD != "actual private report" {
		t.Fatal(selected, e)
	}
	if b.Manager.LiveCount() != 0 {
		t.Fatal("persisted ingest fixture launched a provider")
	}
}
func TestSwarmWebhookUsesActualWorkspaceSecretAndRejectsCommandsAndForeignPaths(t *testing.T) {
	f := privateIngest(t)
	w := f.world
	b := w.options.Runtime.Bindings()
	ctx := context.Background()
	path := "/api/v1/webhooks/swarm/" + w.workspace.ID + "/" + f.swarm
	send := func(body, key string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if key != "" {
			r.Header.Set("X-Otto-Webhook-Key", key)
		}
		out := httptest.NewRecorder()
		w.handler.ServeHTTP(out, r)
		return out
	}
	if out := send("{", ""); out.Code != 400 {
		t.Fatal(out.Code, out.Body.String())
	}
	if out := send(`{"goal":"Private"}`, ""); out.Code != 404 {
		t.Fatal(out.Code, out.Body.String())
	}
	if e := channelsrepo.NewIntegrationsRepo(b.Store).Upsert(ctx, channelsrepo.IntegrationInput{WorkspaceID: w.workspace.ID, Channel: channelmodel.Webhook, Enabled: true}); e != nil {
		t.Fatal(e)
	}
	if e := b.Secrets.Put("chan-bot-"+w.workspace.ID+"-webhook", "private-synthetic-webhook-key"); e != nil {
		t.Fatal(e)
	}
	if out := send(`{"goal":"Private"}`, "wrong"); out.Code != 401 {
		t.Fatal(out.Code, out.Body.String())
	}
	if out := send(`{"goal":"Private","goals":[{"title":"Must refuse","verify_cmd":"private command text"}]}`, "private-synthetic-webhook-key"); out.Code != 400 || !strings.Contains(out.Body.String(), "goals[0].verify_cmd is not accepted") {
		t.Fatal(out.Code, out.Body.String())
	}
	if out := send(`{"goal":"Private","repo_path":"/private/unregistered"}`, "private-synthetic-webhook-key"); out.Code != 400 || !strings.Contains(out.Body.String(), "registered in this workspace") {
		t.Fatal(out.Code, out.Body.String())
	}
	out := send(`{"goal":"Private plan only","start":false,"goals":[{"title":"Private goal","verify_cmd":"   "}]}`, "private-synthetic-webhook-key")
	if out.Code != 202 {
		t.Fatal(out.Code, out.Body.String())
	}
	var ack struct {
		ProjectID string `json:"project_id"`
		Started   bool   `json:"started"`
	}
	if e := json.Unmarshal(out.Body.Bytes(), &ack); e != nil || ack.ProjectID == "" || ack.Started {
		t.Fatal(ack, e)
	}
	goals, e := w.repo.ListGoalsForProject(ctx, ack.ProjectID)
	if e != nil || len(goals) != 1 || goals[0].VerifyCmd != nil || goals[0].CreatedBy != w.root.ID {
		t.Fatal(goals, e)
	}
}
