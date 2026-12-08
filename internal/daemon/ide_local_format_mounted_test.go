package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"otto/internal/access"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func TestMountedIDELocalFormatGoDraft(t *testing.T) {
	ctx := context.Background()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Home = func() (string, bool) { return home, true }
	})
	owner, _ := seedAccount(t, f, "format-owner", true)
	editor, token := seedAccount(t, f, "format-editor", false)
	outsider, outsiderToken := seedAccount(t, f, "format-outsider", false)
	project, other := filepath.Join(home, "project"), filepath.Join(home, "other")
	for _, root := range []string{project, other} {
		if err = os.Mkdir(root, 0700); err != nil {
			t.Fatal(err)
		}
	}
	ws := workspaces.New(f.store)
	workspace, err := ws.Create(ctx, "Format Go", project, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = ws.SetMember(ctx, workspace.ID, editor.ID, workspaces.Editor); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{editor.ID, outsider.ID} {
		if err = f.app.grants.SetGrants(ctx, id, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); err != nil {
			t.Fatal(err)
		}
	}

	const saved = "package demo\r\n\r\nfunc f() { println(1) }\r\n"
	const draft = "package demo\nfunc f(){println(\"שלום 3\")}\n"
	const formatted = "package demo\n\nfunc f() { println(\"שלום 3\") }\n"
	source, outside := filepath.Join(project, "main.go"), filepath.Join(other, "main.go")
	for _, path := range []string{source, outside} {
		if err = os.WriteFile(path, []byte(saved), 0600); err != nil {
			t.Fatal(err)
		}
		if err = os.Chmod(path, 0640); err != nil {
			t.Fatal(err)
		}
	}
	callFormat := func(path, body, token string, imports *bool, want int) map[string]any {
		t.Helper()
		payload := map[string]any{
			"target": map[string]any{
				"kind": "local", "root": project, "workspace_id": workspace.ID, "additional_roots": []string{other},
			},
			"path": path, "language": "go", "content": body,
		}
		if imports != nil {
			payload["organize_imports"] = *imports
		}
		data, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		resp := call(t, f.app.handler, "POST", "/api/v1/ide/lsp/format", string(data), token, nil)
		status(t, resp, want)
		return jsonBody(t, resp)
	}
	formatOnly, optimize := false, true
	got := callFormat("main.go", draft, token, &formatOnly, http.StatusOK)
	if got["formatted"] != formatted || got["changed"] != true || got["formatter"] != "gofmt" {
		t.Fatalf("unexpected format response: %v", got)
	}
	got = callFormat(source, formatted, token, nil, http.StatusOK)
	if got["formatted"] != formatted || got["changed"] != false || got["formatter"] != "gofmt" {
		t.Fatalf("repeated format is not idempotent: %v", got)
	}
	const invalidDraft = "package demo\nfunc f(\n"
	got = callFormat(source, invalidDraft, token, &formatOnly, http.StatusOK)
	if got["formatted"] != invalidDraft || got["changed"] != false || got["formatter"] != "builtin" {
		t.Fatalf("invalid draft was modified: %v", got)
	}
	callFormat(source, draft, outsiderToken, &formatOnly, http.StatusForbidden)
	callFormat(outside, draft, token, &formatOnly, http.StatusForbidden)
	callFormat(source, draft, token, &optimize, http.StatusBadRequest)
	for _, path := range []string{source, outside} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != saved {
			t.Fatalf("format modified saved CRLF bytes: %q, %v", got, err)
		}
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0640 {
			t.Fatalf("format modified saved file mode: %v, %v", info, err)
		}
	}
}
