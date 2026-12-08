package sessionshttp

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/access"
	"otto/internal/filesystemhttp"
	"otto/internal/secretpaths"
	"otto/internal/sessionmodel"
	"otto/internal/sessionnetwork"
	"otto/internal/sessionsrepo"
	"path/filepath"
	"strings"
	"testing"
)

func TestSessionAuxSourceOwnerFilesSlashAndNetworkWithoutChild(t *testing.T) {
	f := setup(t)
	cwd := f.ws.RootPath
	os.MkdirAll(filepath.Join(cwd, ".claude/commands"), 0700)
	os.WriteFile(filepath.Join(cwd, ".claude/commands/hello.md"), []byte("# Project hello"), 0600)
	os.WriteFile(filepath.Join(cwd, "readme.md"), []byte("session note"), 0600)
	s, e := f.repo.Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: f.ws.ID, Kind: sessionmodel.Agent, Provider: "claude", CWD: cwd, Title: "offline", CreatedBy: f.users["owner"].ID, Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	h := f.handler.(*handler)
	h.o.Files = filesystemhttp.NewSessionFiles(t.TempDir(), secretpaths.NewProtectedSet(secretpaths.Env{Home: t.TempDir()}))
	h.o.SlashRoots = func() (string, string) { return t.TempDir(), t.TempDir() }
	h.o.NetworkStore = f.store
	access.NewGrantsRepo(f.store).SetGrants(context.Background(), f.users["owner"].ID, []access.Grant{{Feature: access.Agents, Capability: access.View}})
	base := "/api/v1/sessions/" + s.ID
	w := f.call(t, "owner", "GET", base+"/files/read?path=readme.md", "")
	expect(t, w, 200)
	if !strings.Contains(w.Body.String(), `"content":"session note"`) {
		t.Fatal(w.Body.String())
	}
	expect(t, f.call(t, "other", "GET", base+"/files/read?path=readme.md", ""), 403)
	expect(t, f.call(t, "owner", "GET", base+"/files/read?path=readme.md", "", "X-Fixture-Agent", s.ID), 403)
	expect(t, f.call(t, "owner", "GET", base+"/files/read?path=../x", ""), 400)
	w = f.call(t, "owner", "GET", base+"/slash-commands", "")
	expect(t, w, 200)
	if !strings.Contains(w.Body.String(), `"name":"hello"`) || !strings.Contains(w.Body.String(), `"name":"compact"`) {
		t.Fatal(w.Body.String())
	}
	expect(t, f.call(t, "other", "GET", base+"/slash-commands", ""), 403)
	w = f.call(t, "root", "GET", base+"/network", "")
	expect(t, w, 200)
	if !strings.Contains(w.Body.String(), `"selected_profile_id":null`) || !strings.Contains(w.Body.String(), `"restart_required":false`) {
		t.Fatal(w.Body.String())
	}
}

// Mirrors direct_network_status_checks_owner_feature_and_bastion_access without
// launching a session or opening the configured SSH transport.
func TestSessionAuxSourceNetworkOwnerFeatureAndBastion(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	h := f.handler.(*handler)
	h.o.NetworkStore = f.store
	for _, name := range []string{"owner", "other"} {
		if e := access.NewGrantsRepo(f.store).SetGrants(ctx, f.users[name].ID, []access.Grant{{Feature: access.Connections, Capability: access.Edit}}); e != nil {
			t.Fatal(e)
		}
	}
	_, e := f.store.Writer.ExecContext(ctx, `INSERT INTO connections(id,workspace_id,name,kind,params_json,created_by,created_at) VALUES('ssh',?,'Office','ssh','{}',?,'2026-01-01T00:00:00Z')`, f.ws.ID, f.users["owner"].ID)
	if e != nil {
		t.Fatal(e)
	}
	p, e := sessionnetwork.NewRepo(f.store).Create(ctx, f.ws.ID, f.users["owner"].ID, sessionnetwork.ProfileInput{Name: "Office", SSHConnectionID: "ssh", Endpoints: []sessionnetwork.Endpoint{{Name: "db", RemoteHost: "db.internal", RemotePort: 5432}}})
	if e != nil {
		t.Fatal(e)
	}
	meta, _ := json.Marshal(map[string]string{"network_profile_id": p.ID})
	s, e := f.repo.Create(ctx, sessionsrepo.NewSession{WorkspaceID: f.ws.ID, Kind: sessionmodel.Agent, Provider: "shell", CWD: f.ws.RootPath, Title: "offline", CreatedBy: f.users["owner"].ID, Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	// Seed the persisted selection; this test never creates a live runtime.
	if e = f.repo.SetMeta(ctx, s.ID, meta); e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/sessions/" + s.ID + "/network"
	expect(t, f.call(t, "other", "GET", path, ""), 403)
	expect(t, f.call(t, "owner", "GET", path, ""), 403)
	policies := access.NewResourceAccessRepo(f.store)
	policy, e := policies.GetPolicy(ctx, access.Connection, "ssh")
	if e != nil {
		t.Fatal(e)
	}
	policy.Mode = access.Legacy
	if _, e = policies.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: f.users["owner"].ID}); e != nil {
		t.Fatal(e)
	}
	w := f.call(t, "owner", "GET", path, "")
	expect(t, w, 200)
	var got sessionNetworkStatus
	if e = json.Unmarshal(w.Body.Bytes(), &got); e != nil {
		t.Fatal(e)
	}
	if got.Status.Status != "stopped" || got.ProfileName == nil || *got.ProfileName != "Office" || !got.RestartRequired || got.SelectedProfileID == nil || *got.SelectedProfileID != p.ID {
		t.Fatal(w.Body.String())
	}
	if e = access.NewGrantsRepo(f.store).SetGrants(ctx, f.users["owner"].ID, nil); e != nil {
		t.Fatal(e)
	}
	expect(t, f.call(t, "owner", "GET", path, ""), 403)
	if e = f.repo.SetMeta(ctx, s.ID, json.RawMessage(`{"network_profile_id":7}`)); e != nil {
		t.Fatal(e)
	}
	expect(t, f.call(t, "root", "GET", path, ""), 400)
}
