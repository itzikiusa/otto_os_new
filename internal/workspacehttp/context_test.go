package workspacehttp

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/workspaces"
)

type contextEngine struct {
	calls []string
	cfg   ContextConfig
	cwd   string
}

func (e *contextEngine) Materialize(_ context.Context, c ContextConfig, cwd, p string) (MaterializeProviderResult, error) {
	e.calls = append(e.calls, p)
	e.cfg = c
	e.cwd = cwd
	return MaterializeProviderResult{Provider: p, FilesWritten: []string{"fixture"}}, nil
}
func (e *contextEngine) Preview(_ context.Context, c ContextConfig, cwd, p string) (PreviewProvider, error) {
	e.calls = append(e.calls, p)
	e.cfg = c
	e.cwd = cwd
	return PreviewProvider{Provider: p, Skills: []PlanSkill{}, Files: []PlanFile{}}, nil
}
func contextSetup(t *testing.T) (*fixture, *contextEngine, string) {
	f := setup(t)
	ws := create(t, f)
	f.as("root")
	e := &contextEngine{}
	var err error
	f.h, err = NewContext(ContextOptions{Options: Options{Repo: f.repo, Resolve: func(*http.Request) (auth.Context, error) { return f.a, nil }, Policy: NewPolicy(f.s, f.guard)}, Engine: e})
	if err != nil {
		t.Fatal(err)
	}
	return f, e, "/api/v1/workspaces/" + ws.ID + "/context"
}
func TestContextRequirementsConfigCASAndScratch(t *testing.T) {
	if _, e := NewContext(ContextOptions{}); e == nil {
		t.Fatal("missing engine accepted")
	}
	f, _, path := contextSetup(t)
	w := call(f, "GET", path, "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var c ContextConfig
	json.Unmarshal(w.Body.Bytes(), &c)
	if !c.IncludeMemory || c.References == nil || c.Skills != nil {
		t.Fatal(c)
	}
	w = call(f, "PUT", path, `{"goal_md":"goal"}`)
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call(f, "PUT", path, `{"skills":[],"soul":"writer","goal_md":"goal","context_version":0}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call(f, "PUT", path, `{"memory_md":"stale","context_version":0}`)
	if w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call(f, "PUT", "/api/v1/workspaces/scratch/context", `{"extra_context_md":"root scratch"}`)
	if w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call(f, "PUT", path, `{"skills":[null]}`)
	if w.Code != 422 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestPreviewOverridesConfinementProviderOrderAndNoMutation(t *testing.T) {
	f, e, path := contextSetup(t)
	w := call(f, "PUT", path, `{"skills":["one"],"soul":"writer","extra_context_md":"saved"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call(f, "POST", path+"/preview", `{"skills":null,"soul":null,"extra_context_md":"draft"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if len(e.calls) != 3 || e.calls[0] != "claude" || e.calls[1] != "codex" || e.calls[2] != "agy" || e.cfg.Skills != nil || e.cfg.Soul != nil || e.cfg.ExtraContextMD != "draft" {
		t.Fatal(e)
	}
	w = call(f, "GET", path, "")
	if !contains(w.Body.String(), `"extra_context_md":"saved"`) {
		t.Fatal(w.Body.String())
	}
	outside := t.TempDir()
	raw, _ := json.Marshal(map[string]string{"cwd": outside})
	w = call(f, "POST", path+"/preview", string(raw))
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	root := filepath.Join(f.home, "created")
	link := filepath.Join(root, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(map[string]string{"cwd": link})
	w = call(f, "POST", path+"/preview", string(raw))
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	e.calls = nil
	w = call(f, "POST", path+"/materialize?provider=arbitrary", "")
	if w.Code != 200 || len(e.calls) != 1 || e.calls[0] != "arbitrary" {
		t.Fatal(w.Code, w.Body.String(), e.calls)
	}
	w = call(f, "POST", path+"/materialize?provider=a&provider=b", "")
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	session := "session"
	f.a.ManagedSessionID = &session
	f.readonly = true
	w = call(f, "POST", path+"/preview", `{}`)
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
func TestConfigMalformedKnownFieldResetsWholeSelection(t *testing.T) {
	c := ConfigFromSettings(map[string]any{"context": map[string]any{"extra_context_md": "must reset", "include_memory": nil}})
	if c.ExtraContextMD != "" || !c.IncludeMemory {
		t.Fatal(c)
	}
	c = ConfigFromSettings(map[string]any{"context": map[string]any{"skills": []string{}, "repo_map_max_lines": json.Number("18446744073709551615")}})
	if c.Skills == nil || c.RepoMapMaxLines == nil || *c.RepoMapMaxLines != ^uint64(0) {
		t.Fatal(c)
	}
}
func TestDefaultSoulRootCredentialAndFixedFile(t *testing.T) {
	f := setup(t)
	store := NewSoulStore(t.TempDir())
	var err error
	f.h, err = NewDefaultSoul(DefaultSoulOptions{Options: Options{Resolve: func(*http.Request) (auth.Context, error) { return f.a, nil }, Policy: NewPolicy(f.s, f.guard)}, Library: store})
	if err != nil {
		t.Fatal(err)
	}
	f.as("root")
	w := call(f, "GET", "/api/v1/library/default-soul", "")
	if w.Code != 200 || w.Body.String() != `{"name":null}` {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call(f, "PUT", "/api/v1/library/default-soul", `{"name":" ../arbitrary pointer "}`)
	if w.Code != 200 || w.Body.String() != `{"name":"../arbitrary pointer"}` {
		t.Fatal(w.Code, w.Body.String())
	}
	session := "session"
	f.a.ManagedSessionID = &session
	w = call(f, "PUT", "/api/v1/library/default-soul", `{"name":"changed"}`)
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	f.as("alice")
	w = call(f, "PUT", "/api/v1/library/default-soul", `{"name":"changed"}`)
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	f.as("root")
	w = call(f, "PUT", "/api/v1/library/default-soul", `{"name":"  "}`)
	if w.Code != 200 || w.Body.String() != `{"name":null}` {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestContextRoleFeatureAndExtractionOrder(t *testing.T) {
	f, _, path := contextSetup(t)
	f.as("alice")
	// Global feature denial precedes handler extraction, even for an owner.
	w := call(f, "PUT", path, `{"include_memory":"bad"}`)
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	f.as("root")
	w = call(f, "PUT", path, `{"include_memory":"bad",`)
	if w.Code != 422 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call(f, "POST", "/api/v1/workspaces/%73cratch/context/preview", `{}`)
	if w.Code != 404 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call(f, "PUT", "/api/v1/workspaces/scratch/context", `{"include_memory":"bad"}`)
	if w.Code != 404 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestMaterializeQueryUsesSourceLenientFormDecoding(t *testing.T) {
	f, e, path := contextSetup(t)
	for _, tt := range []struct{ query, want string }{{"provider=a;b", "a;b"}, {"provider=%FF%FF", "\uFFFD\uFFFD"}, {"provider=%GG", "%GG"}, {"%70rovider=a+b", "a b"}, {"ignored=%GG&provider=", ""}} {
		e.calls = nil
		w := call(f, "POST", path+"/materialize?"+tt.query, "")
		if w.Code != 200 || len(e.calls) != 1 || e.calls[0] != tt.want {
			t.Fatalf("%s: %d %s calls=%q", tt.query, w.Code, w.Body.String(), e.calls)
		}
	}
}
func TestSoulStoreAtomicPermissionsSymlinkAndInvalidUTF8(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(t.TempDir(), "pointer")
	if err := os.WriteFile(target, []byte("old"), 0751); err != nil {
		t.Fatal(err)
	}
	// WriteFile applies the ambient umask; set the intended existing mode
	// explicitly so the preservation assertion tests the store, not the runner.
	if err := os.Chmod(target, 0751); err != nil {
		t.Fatal(err)
	}
	pointer := filepath.Join(root, "default-soul.txt")
	if err := os.Symlink(target, pointer); err != nil {
		t.Fatal(err)
	}
	store := NewSoulStore(root)
	if err := store.SetDefaultSoul("  next  "); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(pointer)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal(info, err)
	}
	info, err = os.Stat(target)
	if err != nil || info.Mode().Perm() != 0751 {
		t.Fatal(info, err)
	}
	if v := store.DefaultSoul(); v == nil || *v != "next" {
		t.Fatal(v)
	}
	if err = os.WriteFile(target, []byte{255}, 0751); err != nil {
		t.Fatal(err)
	}
	if store.DefaultSoul() != nil {
		t.Fatal("invalid UTF8 accepted")
	}
}

func TestContextFeatureAndWorkspaceRoleAxes(t *testing.T) {
	f, e, path := contextSetup(t)
	f.as("alice")
	grant := func(user string, cap access.Capability) {
		t.Helper()
		if err := access.NewGrantsRepo(f.s).SetGrants(context.Background(), user, []access.Grant{{Feature: access.Context, Capability: cap}}); err != nil {
			t.Fatal(err)
		}
	}
	grant("alice", access.View)
	for _, method := range []string{"GET", "HEAD"} {
		if w := call(f, method, path, ""); w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if w := call(f, "POST", path+"/preview", `{}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := call(f, "POST", path+"/materialize", ""); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	grant("alice", access.Edit)
	e.calls = nil
	if w := call(f, "POST", path+"/materialize", ""); w.Code != 200 || len(e.calls) != 3 {
		t.Fatal(w.Code, w.Body.String(), e.calls)
	}
	if w := call(f, "PUT", path, `{}`); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	id := strings.TrimSuffix(strings.TrimPrefix(path, "/api/v1/workspaces/"), "/context")
	if err := f.repo.ReplaceMembers(context.Background(), id, []workspaces.SetMemberEntry{{UserID: "bob", Role: workspaces.Viewer}}); err != nil {
		t.Fatal(err)
	}
	grant("bob", access.Admin)
	f.as("bob")
	if w := call(f, "POST", path+"/preview", `{}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, method := range []string{"PUT", "POST"} {
		route := path
		body := `{}`
		if method == "POST" {
			route += "/materialize"
			body = ""
		}
		if w := call(f, method, route, body); w.Code != 403 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}
