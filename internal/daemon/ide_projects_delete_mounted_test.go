package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"otto/internal/access"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func TestMountedIDENamedProjectsDeletePreservesRepository(t *testing.T) {
	ctx := context.Background()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := integrated(t, func(_ *state.Store, options *BootOptions) {
		options.Home = func() (string, bool) { return home, true }
	})
	owner, ownerToken := seedAccount(t, f, "project-delete-owner", false)
	peer, peerToken := seedAccount(t, f, "project-delete-peer", false)
	for _, id := range []string{owner.ID, peer.ID} {
		if err := f.app.grants.SetGrants(ctx, id, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(home, "repo")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "kept.txt")
	const content = "repository data\n"
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	stat := func(path string) os.FileInfo {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return info
	}
	dirBefore, fileBefore := stat(dir), stat(path)
	repo := workspaces.New(f.store)
	workspace, err := repo.Create(ctx, "Delete fixture workspace", dir, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.SetMember(ctx, workspace.ID, peer.ID, workspaces.Editor); err != nil {
		t.Fatal(err)
	}

	const route = "/api/v1/ide/projects"
	save := func(id string) ideSavedProject {
		t.Helper()
		body, err := json.Marshal(map[string]any{"id": id, "name": id, "primary_root": dir})
		if err != nil {
			t.Fatal(err)
		}
		response := call(t, f.app.handler, http.MethodPost, route, string(body), ownerToken, nil)
		status(t, response, http.StatusOK)
		var result struct {
			Project ideSavedProject `json:"project"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result.Project
	}
	toRemove := save("projet café")
	sibling := save("sibling project")
	routeForID := route + "/" + url.PathEscape(toRemove.ID)
	status(t, call(t, f.app.handler, http.MethodDelete, routeForID, "", "", nil), http.StatusUnauthorized)
	status(t, call(t, f.app.handler, http.MethodDelete, routeForID, "", peerToken, nil), http.StatusForbidden)
	checkIDENamedProjects(t, f, ownerToken, []ideSavedProject{toRemove, sibling})

	for i := 0; i < 2; i++ {
		response := call(t, f.app.handler, http.MethodDelete, routeForID, "", ownerToken, nil)
		status(t, response, http.StatusOK)
		if jsonBody(t, response)["ok"] != true {
			t.Fatal(response.Body.String())
		}
		checkIDENamedProjects(t, f, ownerToken, []ideSavedProject{sibling})
	}
	status(t, call(t, f.app.handler, http.MethodDelete, route+"/%66olders", "", ownerToken, nil), http.StatusNotFound)
	if after := stat(dir); !os.SameFile(dirBefore, after) || dirBefore.Mode() != after.Mode() {
		t.Fatal("named-project removal replaced or modified the repository directory")
	}
	if after := stat(path); !os.SameFile(fileBefore, after) || fileBefore.Mode() != after.Mode() || !fileBefore.ModTime().Equal(after.ModTime()) {
		t.Fatal("named-project removal replaced or modified the repository file")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != content {
		t.Fatalf("repository data changed: %q, %v", data, err)
	}

	dataDir, err := ownedStateDirectory(ctx, f.store)
	if err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(dataDir, "ide-projects.json")
	const predecessor = `[{"id":"sibling project","name":"Legacy project"}]`
	if err := os.WriteFile(legacy, []byte(predecessor), 0600); err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.app.handler, http.MethodDelete, route+"/"+url.PathEscape(sibling.ID), "", ownerToken, nil), http.StatusServiceUnavailable)
	checkIDENamedProjects(t, f, ownerToken, []ideSavedProject{sibling})
	if data, err := os.ReadFile(legacy); err != nil || string(data) != predecessor {
		t.Fatalf("predecessor named project file changed: %q, %v", data, err)
	}
}
