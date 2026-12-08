package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func TestMountedIDENamedProjectsSave(t *testing.T) {
	ctx := context.Background()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := integrated(t, func(_ *state.Store, options *BootOptions) {
		options.Home = func() (string, bool) { return home, true }
	})
	owner, ownerToken := seedAccount(t, f, "project-save-owner", false)
	peer, peerToken := seedAccount(t, f, "project-save-peer", false)
	viewer, viewerToken := seedAccount(t, f, "project-save-viewer", false)

	root := filepath.Join(home, "workspace")
	primary := filepath.Join(root, "principal")
	secondary := filepath.Join(root, "membre")
	outside := filepath.Join(home, "unshared")
	for _, path := range []string{primary, secondary, outside} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	repo := workspaces.New(f.store)
	workspace, err := repo.Create(ctx, "Named project fixture", root, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.SetMember(ctx, workspace.ID, peer.ID, workspaces.Editor); err != nil {
		t.Fatal(err)
	}
	if err := repo.SetMember(ctx, workspace.ID, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	grantEdit := func(id string) {
		t.Helper()
		if err := f.app.grants.SetGrants(ctx, id, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); err != nil {
			t.Fatal(err)
		}
	}
	grantEdit(owner.ID)
	grantEdit(viewer.ID)

	const route = "/api/v1/ide/projects"
	post := func(token string, body any, code int) ideSavedProject {
		t.Helper()
		payload, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		response := call(t, f.app.handler, http.MethodPost, route, string(payload), token, nil)
		status(t, response, code)
		var result struct {
			Project ideSavedProject `json:"project"`
		}
		if code == http.StatusOK {
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if _, err := time.Parse(time.RFC3339Nano, result.Project.UpdatedAt); err != nil {
				t.Fatal(err)
			}
		}
		return result.Project
	}

	// The installed project Settings action always sends an explicit client ID.
	request := map[string]any{
		"id": "proj-rc6-fixture", "name": "  Projet partagé  ", "primary_root": primary,
		"folders": []string{primary, secondary + "/", secondary}, "pinned": true,
	}
	post("", request, http.StatusUnauthorized)
	post(peerToken, request, http.StatusForbidden)
	post(viewerToken, request, http.StatusForbidden)
	grantEdit(peer.ID)
	request["folders"] = []string{primary, outside}
	post(ownerToken, request, http.StatusForbidden)
	checkIDENamedProjects(t, f, ownerToken, []ideSavedProject{})

	request["folders"] = []string{primary, secondary + "/", secondary}
	saved := post(ownerToken, request, http.StatusOK)
	want := ideSavedProject{
		ID: "proj-rc6-fixture", Name: "Projet partagé", PrimaryRoot: primary,
		Folders: []string{primary, secondary}, Pinned: true, UpdatedAt: saved.UpdatedAt,
	}
	if !reflect.DeepEqual(saved, want) {
		t.Fatalf("saved project = %+v, want %+v", saved, want)
	}
	checkIDENamedProjects(t, f, ownerToken, []ideSavedProject{want})

	request["name"] = "Foreign overwrite"
	post(peerToken, request, http.StatusForbidden)
	checkIDENamedProjects(t, f, ownerToken, []ideSavedProject{want})

	// Older callers may omit the ID and use folders[0] for primary_root.
	withoutID := map[string]any{"name": "Sans ID", "folders": []string{primary}}
	first := post(ownerToken, withoutID, http.StatusOK)
	retry := post(ownerToken, withoutID, http.StatusOK)
	if first.ID == "" || first.ID != retry.ID || retry.PrimaryRoot != primary {
		t.Fatalf("generated project identity changed on retry: %+v, %+v", first, retry)
	}
	checkIDENamedProjects(t, f, ownerToken, []ideSavedProject{want, retry})
}

func TestMountedIDENamedProjectsSavePreservesLegacyFile(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	f := integrated(t, func(_ *state.Store, options *BootOptions) {
		options.Home = func() (string, bool) { return home, true }
	})
	_, token := seedAccount(t, f, "project-save-legacy", true)
	dataDir, err := ownedStateDirectory(ctx, f.store)
	if err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(dataDir, "ide-projects.json")
	const old = `[{"id":"same-id","name":"Legacy project"}]`
	if err := os.WriteFile(legacy, []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(map[string]any{"id": "same-id", "name": "New name", "primary_root": home})
	if err != nil {
		t.Fatal(err)
	}
	const route = "/api/v1/ide/projects"
	status(t, call(t, f.app.handler, http.MethodPost, route, string(payload), token, nil), http.StatusServiceUnavailable)
	status(t, call(t, f.app.handler, http.MethodGet, route, "", token, nil), http.StatusServiceUnavailable)
	if after, err := os.ReadFile(legacy); err != nil || string(after) != old {
		t.Fatalf("predecessor project file changed: %q, %v", after, err)
	}
}
