package libraryhttp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"otto/internal/auth"
	"otto/internal/contextengine"
	"otto/internal/core"
)

func TestGuardedSkillSaveAndReopenUseInstalledInventoryAfterCommit(t *testing.T) {
	f := setup(t)
	if err := f.lib.PutSkill("fixture", "saved prompt and graph reference"); err != nil {
		t.Fatal(err)
	}
	const relative = "references/notes.md"
	const original = "initial Unicode draft — fixture"
	const changed = "new prompt • keep exact spacing  "
	if err := f.lib.WriteSkillFile("fixture", relative, original); err != nil {
		t.Fatal(err)
	}
	inventoryCalls := 0
	active := true
	deny := false
	f.h, _ = New(Options{
		Library: f.lib, Resolve: func(*http.Request) (auth.Context, error) {
			if deny {
				return auth.Context{}, core.Error{Kind: core.Unauthorized}
			}
			return f.a, nil
		}, Policy: NewPolicy(f.s, f.guard), Env: f.lookup, TempDir: f.tmp,
		SkillInventory: func(_ context.Context, root string) ([]contextengine.SkillFile, bool) {
			inventoryCalls++
			canonical, err := filepath.EvalSymlinks(filepath.Join(f.lib.Root, "skills", "fixture"))
			if err != nil || root != canonical {
				t.Fatalf("unbound inventory root: %s", root)
			}
			got, err := os.ReadFile(filepath.Join(root, relative))
			if err != nil || string(got) != changed {
				t.Fatalf("worker invoked before publication: %q %v", got, err)
			}
			return f.lib.ListSkillFiles("fixture"), active
		},
	})
	api := "/api/v1/library/skills/fixture/file"
	read := func() *httptestResult {
		w := call(f, "GET", api+"?path=references/notes.md", "", "")
		mustCode(t, w, 200)
		var got httptestResult
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return &got
	}
	before := read()
	if before.Content != original || before.Hash != fmt.Sprintf("%x", sha256.Sum256([]byte(original))) {
		t.Fatal(before)
	}
	body, _ := json.Marshal(map[string]any{"path": relative, "content": changed, "if_hash": before.Hash, "report": true})
	deny = true
	mustCode(t, js(f, "PUT", api, string(body)), 401)
	deny = false
	f.as("reader")
	mustCode(t, js(f, "PUT", api, string(body)), 403)
	if inventoryCalls != 0 {
		t.Fatal("denied writes reached installed worker")
	}
	f.as("root")
	saved := js(f, "PUT", api, string(body))
	mustCode(t, saved, 200)
	if inventoryCalls != 1 {
		t.Fatal("ordinary guarded save did not cross installed boundary")
	}
	stale := js(f, "PUT", api, string(body))
	mustCode(t, stale, 409)
	reopened := read()
	if reopened.Content != changed || reopened.Hash != fmt.Sprintf("%x", sha256.Sum256([]byte(changed))) ||
		!strings.Contains(stale.Body.String(), reopened.Hash) || inventoryCalls != 1 {
		t.Fatal("conflict changed saved bytes or touched the worker", reopened, stale.Body.String(), inventoryCalls)
	}
	f.as("reader")
	files := call(f, "GET", api+"s", "", "")
	mustCode(t, files, 200)
	if inventoryCalls != 2 || files.Body.String() != saved.Body.String() {
		t.Fatal("reopened file tree differs", inventoryCalls, files.Body.String(), saved.Body.String())
	}
	active = false
	fallback := call(f, "GET", api+"s", "", "")
	mustCode(t, fallback, 200)
	if inventoryCalls != 3 || fallback.Body.String() != files.Body.String() {
		t.Fatal("worker failure did not use exact native inventory")
	}
	if got := f.lib.GetSkill("fixture"); got == nil || got.Body != "saved prompt and graph reference" {
		t.Fatal("changing a supporting file altered the saved skill prompt", got)
	}
}

type httptestResult struct {
	Content string `json:"content"`
	Hash    string `json:"hash"`
}

func TestTwoSkillFileSavesWithSameBaseCannotBothWin(t *testing.T) {
	f := setup(t)
	if err := f.lib.PutSkill("fixture", "first"); err != nil {
		t.Fatal(err)
	}
	base := fmt.Sprintf("%x", sha256.Sum256([]byte("first")))
	var wg sync.WaitGroup
	status := make(chan int, 2)
	for _, body := range []string{"second", "third"} {
		wg.Go(func() {
			req, _ := json.Marshal(map[string]string{"path": "SKILL.md", "if_hash": base, "content": body})
			status <- js(f, "PUT", "/api/v1/library/skills/fixture/file", string(req)).Code
		})
	}
	wg.Wait()
	close(status)
	count := map[int]int{}
	for code := range status {
		count[code]++
	}
	if count[200] != 1 || count[409] != 1 {
		t.Fatal(count)
	}
}
