package gamehttp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
)

func TestReviewManagedReadOnlyAdmissionBeforeGameJSON(t *testing.T) {
	h, server, owner, repo := setup(t)
	actor, e := repo.Authenticate(context.Background(), owner)
	if e != nil {
		t.Fatal(e)
	}
	workspace, e := workspaces.New(h.o.Store).Create(context.Background(), "Private readonly game", t.TempDir(), actor.EffectiveUser.ID)
	if e != nil {
		t.Fatal(e)
	}
	session, e := sessionsrepo.New(h.o.Store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: workspace.ID, CreatedBy: actor.EffectiveUser.ID, Kind: sessionmodel.Agent, Provider: "claude", Title: "Private readonly", CWD: workspace.RootPath, Meta: json.RawMessage(`{"read_only":true}`)})
	if e != nil {
		t.Fatal(e)
	}
	managed, _, e := repo.IssueSessionAPIToken(context.Background(), actor.EffectiveUser.ID, session.ID)
	if e != nil {
		t.Fatal(e)
	}
	req, e := http.NewRequest("POST", server.URL+"/api/v1/game-rooms", strings.NewReader("{"))
	if e != nil {
		t.Fatal(e)
	}
	req.Header.Set("Authorization", "Bearer "+managed)
	req.Header.Set("Content-Type", "application/json")
	response, e := server.Client().Do(req)
	if e != nil {
		t.Fatal(e)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	if response.StatusCode != 403 || !strings.Contains(string(body), "read-only") {
		t.Fatalf("source read-only global admission must precede JSON: HTTP%d (private response %d bytes)", response.StatusCode, len(body))
	}
}
func TestReviewCorruptSerdeSettingDoesNotCreateGame(t *testing.T) {
	h, server, owner, _ := setup(t)
	// Syntax-valid JSON is not necessarily a valid serde_json::Value. The
	// source SettingsRepo::get must reject this persisted overflow before open.
	if _, e := h.o.Store.Writer.Exec(`INSERT INTO settings(key,value_json) VALUES('room_public_origin','1e400')`); e != nil {
		t.Fatal(e)
	}
	req, e := http.NewRequest("POST", server.URL+"/api/v1/game-rooms", strings.NewReader(`{"name":"Host","config":{"game":"shooter","map":"isle"}}`))
	if e != nil {
		t.Fatal(e)
	}
	req.Header.Set("Authorization", "Bearer "+owner)
	req.Header.Set("Content-Type", "application/json")
	response, e := server.Client().Do(req)
	if e != nil {
		t.Fatal(e)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	if response.StatusCode != 500 {
		t.Fatalf("source bad json column must refuse create: HTTP%d (private response %d bytes)", response.StatusCode, len(body))
	}
}
