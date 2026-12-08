package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"otto/internal/access"
	"otto/internal/secrets"
	"otto/internal/state"
)

func TestIntegratedJenkinsRegistersControllerWithHostOwnedCredential(t *testing.T) {
	ctx := context.Background()
	secretDir := t.TempDir()
	vault := secrets.NewFileStore(secretDir)
	f := integrated(t, func(_ *state.Store, options *BootOptions) {
		options.Secrets = vault
	})
	owner, root := seedAccount(t, f, "ci-registration-owner", true)
	editor, editToken := seedAccount(t, f, "ci-registration-editor", false)
	if err := f.app.grants.SetGrants(ctx, editor.ID, []access.Grant{{Feature: access.Ci, Capability: access.Edit}}); err != nil {
		t.Fatal(err)
	}
	var originHits atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		originHits.Add(1)
	}))
	defer peer.Close()

	const token = "synthetic-Jenkins-registration-credential"
	body := map[string]any{
		"name": " Private Jenkins ", "url": peer.URL + "/jenkins?drop=this#fragment",
		"username": " fixture-ci ", "token": " " + token + " ", "allow_private": true,
	}
	post := func(bearer string, fields map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		raw, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		return call(t, f.app.handler, http.MethodPost, jenkinsControllersRoute, string(raw), bearer, nil)
	}
	status(t, post("", body), http.StatusUnauthorized)
	status(t, post(editToken, body), http.StatusForbidden)
	body["allow_private"] = false
	status(t, post(root, body), http.StatusBadRequest)
	body["allow_private"] = true
	body["token"] = " "
	status(t, post(root, body), http.StatusBadRequest)
	body["token"] = " " + token + " "
	body["environment"] = "broken"
	status(t, post(root, body), http.StatusUnprocessableEntity)
	delete(body, "environment")
	if _, err := os.Stat(filepath.Join(secretDir, secrets.PlaintextFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unauthorized or invalid registration changed the credential store: %v", err)
	}
	requireJenkinsWire(t, call(t, f.app.handler, http.MethodGet, jenkinsControllersRoute, "", root, nil), "[]")

	created := post(root, body)
	status(t, created, http.StatusCreated)
	row := jsonBody(t, created)
	id, ok := row["id"].(string)
	if !ok || id == "" || row["name"] != "Private Jenkins" || row["username"] != "fixture-ci" ||
		row["url"] != peer.URL+"/jenkins/" || row["environment"] != "dev" || row["has_token"] != true ||
		row["allow_private"] != true || row["created_by"] != owner.ID || row["created_at"] == "" ||
		row["created_at"] != row["updated_at"] || strings.Contains(created.Body.String(), token) ||
		row["secret_ref"] != nil || row["token"] != nil {
		t.Fatal("unexpected or sensitive controller response")
	}
	ref := "jenkins-" + id
	if stored, found, err := vault.Get(ref); err != nil || !found || stored != token {
		t.Fatal("controller did not store its token under the host-owned reference")
	}
	var savedRef, auditDetail string
	if err := f.store.Reader.QueryRowContext(ctx, "SELECT secret_ref FROM jenkins_controllers WHERE id=?", id).Scan(&savedRef); err != nil || savedRef != ref {
		t.Fatal("controller did not commit only the token reference to SQLite")
	}
	if err := f.store.Reader.QueryRowContext(ctx,
		"SELECT detail FROM audit_log WHERE action='jenkins.controller_create' AND target=? AND user_id=?", id, owner.ID).
		Scan(&auditDetail); err != nil || strings.Contains(auditDetail, token) || strings.Contains(auditDetail, ref) {
		t.Fatal("registration audit is missing or sensitive")
	}
	listed := call(t, f.app.handler, http.MethodGet, jenkinsControllersRoute, "", editToken, nil)
	status(t, listed, http.StatusOK)
	requireJenkinsWire(t, listed, "["+created.Body.String()+"]")
	reopened := call(t, f.app.handler, http.MethodGet, jenkinsControllersRoute+"/"+id, "", editToken, nil)
	status(t, reopened, http.StatusOK)
	requireJenkinsWire(t, reopened, created.Body.String())

	body["workspace_id"] = "01M93TV93P8HM2QKG2Z3G8F0E0"
	status(t, post(root, body), http.StatusInternalServerError)
	secretsRaw, err := os.ReadFile(filepath.Join(secretDir, secrets.PlaintextFile))
	if err != nil {
		t.Fatal(err)
	}
	var keys map[string]string
	if json.Unmarshal(secretsRaw, &keys) != nil || len(keys) != 1 || keys[ref] != token {
		t.Fatal("failed SQLite insert left an orphaned Jenkins secret")
	}
	if originHits.Load() != 0 {
		t.Fatal("controller registration or metadata reads connected to Jenkins")
	}
}
