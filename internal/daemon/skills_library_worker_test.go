package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/contextengine"
	"otto/internal/core"
	"otto/internal/libraryhttp"
	"otto/internal/spa"
)

func TestQualifiedSkillsInventoryRejectsMissingAndForeignRecords(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "SKILL.md"), []byte("prompt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "SKILL.md"), filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	const skill = `{"path":"SKILL.md","size":6,"binary":false}`
	for _, tc := range []struct {
		name, frame string
		valid       bool
	}{
		{"valid", `{"version":1,"output":[` + skill + `]}`, true},
		{"old worker", `{"version":1,"error":"unsupported worker operation"}`, false},
		{"null rows", `{"version":1,"output":null}`, false},
		{"partial tree", `{"version":1,"output":[]}`, false},
		{"alias", `{"version":1,"output":[` + skill + `,{"path":"alias","size":6}]}`, false},
		{"false metadata", `{"version":1,"output":[{"path":"SKILL.md","size":7}]}`, false},
		{"escaping path", `{"version":1,"output":[{"path":"../other","size":6},` + skill + `]}`, false},
		{"duplicate", `{"version":1,"output":[` + skill + `,` + skill + `]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if rows := qualifiedSkillsInventory(root, []byte(tc.frame)); (rows != nil) != tc.valid {
				t.Fatalf("inventory qualification = %#v, want valid=%t", rows, tc.valid)
			}
		})
	}
}

func TestInstalledSkillsInventoryRequestDeadlineFallsBackWhileBusy(t *testing.T) {
	if skillsInventoryWait != 150*time.Millisecond {
		t.Fatal("ordinary Skills inventory changed its request budget")
	}
	life, closeLife := context.WithTimeout(context.Background(), 3*time.Second)
	defer closeLife()
	started := make(chan struct{}, 2)
	canceled := make(chan error, 2)
	release := make(chan struct{})
	defer close(release)
	resolve := func(slug string) (*spa.VerifiedActivePluginUI, bool) {
		return &spa.VerifiedActivePluginUI{Worker: spa.VerifiedFirstPartyWorker{SHA256: skillsInventoryPin}}, slug == "skills-lab"
	}
	inventory := newInstalledSkillsInventory(life, resolve, t.TempDir(), skillsInventoryWait,
		func(ctx context.Context, _ string, _ spa.VerifiedFirstPartyWorker, _ []byte) ([]byte, error) {
			started <- struct{}{}
			<-ctx.Done()
			canceled <- ctx.Err()
			<-release
			return nil, ctx.Err()
		})
	root := t.TempDir()
	first := make(chan error, 1)
	go func() {
		_, err := inventory(life, root)
		first <- err
	}()
	select {
	case <-started:
	case <-life.Done():
		t.Fatal("fixture transport did not start")
	}
	select {
	case err := <-first:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("ordinary request did not fall back at its deadline: %v", err)
		}
	case <-life.Done():
		t.Fatal("ordinary request waited for transport cleanup")
	}
	select {
	case err := <-canceled:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("transport did not inherit the request deadline: %v", err)
		}
	case <-life.Done():
		t.Fatal("transport cancellation did not arrive")
	}
	if _, err := inventory(life, root); !errors.Is(err, errSkillsInventoryBusy) {
		t.Fatalf("a second request entered while the timed-out worker was still cleaning up: %v", err)
	}
}

func TestOrdinaryLibrarySkillSaveAndReopenWithRC19InstalledInventory(t *testing.T) {
	activation := os.Getenv("OTTO_TEST_SKILLS_LIBRARY_ACTIVATION")
	if activation == "" {
		t.Skip("requires assigned isolated fixture slot and sealed Skills Lab activation")
	}
	packageUI := spa.NewFirstPartyPluginUI(activation)
	pkg, ok := packageUI.ResolveActive("skills-lab")
	if !ok || pkg.Worker.SHA256 != skillsInventoryPin ||
		pkg.Version != "v0.9.5-rc.19" || pkg.UIManifestSHA256 != "9666b8d91cb1a156703546e26a8ac491e142788a11e18fd75b8321edf95052b9" {
		t.Fatal("wrong sealed Skills Lab package")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s, err := featureFixtureStore(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	tokens := auth.New(s)
	for _, id := range []string{"owner", "reader"} {
		_, err := s.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at)
			VALUES(?,?,'fixture',?,?,'2026-01-01T00:00:00Z')`, id, id, id, id == "owner")
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := access.NewGrantsRepo(s).SetGrants(ctx, "reader", []access.Grant{{Feature: access.Skills, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	owner, err := tokens.Issue(ctx, "owner")
	if err != nil {
		t.Fatal(err)
	}
	reader, err := tokens.Issue(ctx, "reader")
	if err != nil {
		t.Fatal(err)
	}
	const route = "/api/v1/library/skills/fixture"
	const rel = "notes/fixture.md"
	const old = "before"
	const changed = "updated prompt with exact spaces  "
	const prompt = "# Retained\n\nPrompt goes here.\n"
	const graph = `{"steps":[{"id":"saved","prompt":"retain verbatim"}]}`
	lib := contextengine.NewLibrary(t.TempDir())
	temp := t.TempDir()
	// The host is permitted to fall back on cold startup. Qualify the exact
	// artifact separately, with the existing transport's bounded call budget.
	runActual := newInstalledSkillsInventory(ctx, packageUI.ResolveActive, temp, 2*time.Second, callSelectedSavedPlanner)
	var actualErr error
	actual := func(ctx context.Context, root string) ([]contextengine.SkillFile, bool) {
		rows, err := runActual(ctx, root)
		actualErr = err
		return rows, err == nil
	}
	unavailable := installedSkillsInventory(ctx, spa.NewFirstPartyPluginUI(t.TempDir()), temp)
	attempted, accepted := 0, 0
	mount := func(reader skillInventoryReader) http.Handler {
		h, err := libraryhttp.New(libraryhttp.Options{
			Library: lib, TempDir: temp, Env: func(string) (string, bool) { return "", false },
			Resolve: func(r *http.Request) (auth.Context, error) {
				token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
				if !ok {
					return auth.Context{}, core.Error{Kind: core.Unauthorized}
				}
				return tokens.Authenticate(r.Context(), token)
			},
			Policy: libraryhttp.NewPolicy(s, func(*http.Request, auth.Context, string) error { return nil }), SkillInventory: func(ctx context.Context, root string) ([]contextengine.SkillFile, bool) {
				attempted++
				want, err := filepath.EvalSymlinks(filepath.Join(lib.Root, "skills", "fixture"))
				if err != nil || root != want {
					t.Fatalf("inventory did not receive the canonical authorized skill directory: %q (%v)", root, err)
				}
				bytes, err := os.ReadFile(filepath.Join(root, rel))
				if err != nil || string(bytes) != changed {
					t.Fatalf("inventory ran before the ordinary save published: %q (%v)", bytes, err)
				}
				files, ok := reader(ctx, root)
				if ok {
					accepted++
				}
				return files, ok
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return h
	}

	if err := lib.PutSkill("fixture", prompt); err != nil {
		t.Fatal(err)
	}
	if err := lib.WriteSkillFile("fixture", rel, old); err != nil {
		t.Fatal(err)
	}
	if err := lib.WriteSkillFile("fixture", "graph.json", graph); err != nil {
		t.Fatal(err)
	}
	if err := lib.WriteSkillFile("fixture", "support.bin", "\x00\x01"); err != nil {
		t.Fatal(err)
	}
	h := mount(actual)
	body, err := json.Marshal(map[string]any{"path": rel, "content": changed, "if_hash": fmt.Sprintf("%x", sha256.Sum256([]byte(old))), "report": true})
	if err != nil {
		t.Fatal(err)
	}
	put := func(token string) *httptest.ResponseRecorder {
		return call(t, h, http.MethodPut, route+"/file", string(body), token, nil)
	}
	status(t, put(""), http.StatusUnauthorized)
	status(t, put(reader), http.StatusForbidden)
	if attempted != 0 || accepted != 0 {
		t.Fatal("unauthorized request reached installed worker")
	}
	saved := put(owner)
	status(t, saved, http.StatusOK)
	if attempted != 1 || accepted != 1 {
		t.Fatalf("save response did not use the released installed Go worker: attempts=%d accepted=%d error=%v", attempted, accepted, actualErr)
	}
	stale := put(owner)
	status(t, stale, http.StatusConflict)
	if hash := jsonBody(t, stale)["current_hash"]; hash != fmt.Sprintf("%x", sha256.Sum256([]byte(changed))) {
		t.Fatalf("stale response did not report the committed full hash: %v", hash)
	}
	if attempted != 1 || accepted != 1 {
		t.Fatal("conflicting save reached installed worker")
	}
	open := call(t, h, http.MethodGet, route+"/files", "", reader, nil)
	status(t, open, http.StatusOK)
	if attempted != 2 || accepted != 2 || open.Body.String() != saved.Body.String() {
		t.Fatalf("reopen did not use the installed Go worker with exact saved inventory: attempts=%d accepted=%d error=%v", attempted, accepted, actualErr)
	}
	var rows []contextengine.SkillFile
	if err := json.Unmarshal(open.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	want := []contextengine.SkillFile{
		{Path: "SKILL.md", Size: uint64(len(prompt))}, {Path: "graph.json", Size: uint64(len(graph))},
		{Path: rel, Size: uint64(len(changed))},
		{Path: "support.bin", Size: 2, Binary: true},
	}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("reopen inventory = %+v, want %+v", rows, want)
	}

	fallback := call(t, mount(unavailable), http.MethodGet, route+"/files", "", reader, nil)
	status(t, fallback, http.StatusOK)
	if attempted != 3 || accepted != 2 || fallback.Body.String() != open.Body.String() {
		t.Fatal("unavailable worker did not preserve exact native reopen response")
	}
	reopened := call(t, h, http.MethodGet, route+"/file?path="+rel, "", reader, nil)
	status(t, reopened, http.StatusOK)
	var file struct{ Content, Hash string }
	if err := json.Unmarshal(reopened.Body.Bytes(), &file); err != nil || file.Content != changed ||
		file.Hash != fmt.Sprintf("%x", sha256.Sum256([]byte(changed))) {
		t.Fatalf("reopened file does not match saved bytes and hash: %+v %v", file, err)
	}
	rawGraph, binary, exists := lib.ReadSkillFile("fixture", "graph.json")
	if !exists || binary || rawGraph != graph {
		t.Fatal("save changed the retained graph file")
	}
	skill := lib.GetSkill("fixture")
	if skill == nil || skill.Body != prompt {
		t.Fatal("save changed the retained SKILL.md prompt")
	}
}
