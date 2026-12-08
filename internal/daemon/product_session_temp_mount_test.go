package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/productrepo"
	"otto/internal/state"
)

// The source modules.rs inject_session fallback is std::env::temp_dir().
// This actual application test observes it at real Manager launch admission,
// before registry lookup: no executable, fake session runner, or provider starts.
func TestApplicationProductInjectSessionUsesCapturedSourceTemporaryDirectory(t *testing.T) {
	for _, viaEnvironment := range []bool{false, true} {
		name := "provider-host-lookup"
		if viaEnvironment {
			name = "captured-environment-raw-alias"
		}
		t.Run(name, func(t *testing.T) {
			safe := t.TempDir()
			captured := "/"
			if viaEnvironment {
				alias := filepath.Join(t.TempDir(), "root-parent")
				if err := os.Symlink("/", alias); err != nil {
					t.Fatal(err)
				}
				// Keep the raw alias/.. bytes. Cleaning would select the fixture parent,
				// while filesystem resolution selects / and source admission refuses it.
				captured = alias + "/.."
			}
			original := captured
			f := integrated(t, func(_ *state.Store, o *BootOptions) {
				if viaEnvironment {
					o.ProviderHost.LookupEnv = nil
					o.Environment = []string{"TMPDIR=" + captured}
				} else {
					prior := o.ProviderHost.LookupEnv
					o.ProviderHost.LookupEnv = func(key string) (string, bool) {
						if key == "TMPDIR" {
							return captured, true
						}
						return prior(key)
					}
				}
			})
			// The host snapshot is constructor-owned; subsequent lookup changes must
			// not redirect an already composed Product runtime.
			captured = safe
			owner, token := seedAccount(t, f, "source-temp-owner", true)
			wsBody, _ := json.Marshal(map[string]string{"name": "source temp admission", "root_path": safe})
			w := call(t, f.app.handler, "POST", "/api/v1/workspaces", string(wsBody), token, nil)
			status(t, w, 200)
			workspace := jsonBody(t, w)["id"].(string)
			repo := productrepo.New(f.store)
			story, err := repo.CreateStory(context.Background(), productrepo.NewStory{WorkspaceID: workspace, SourceKind: "draft", SourceKey: "TEMP", Title: "Captured temporary directory", CreatedBy: owner.ID})
			if err != nil {
				t.Fatal(err)
			}
			route := "/api/v1/workspaces/" + workspace + "/product/stories/" + story.ID + "/inject-session"
			const unavailable = "private-source-temp-provider-must-never-execute"
			body := func(cwd *string) string {
				m := map[string]string{"provider": unavailable}
				if cwd != nil {
					m["cwd"] = *cwd
				}
				b, e := json.Marshal(m)
				if e != nil {
					t.Fatal(e)
				}
				return string(b)
			}
			w = call(t, f.app.handler, "POST", route, body(nil), token, nil)
			status(t, w, 400)
			var problem struct {
				Message string `json:"message"`
			}
			if err = json.Unmarshal(w.Body.Bytes(), &problem); err != nil {
				t.Fatal(err, w.Body.String())
			}
			if problem.Message != "invalid: refusing to start an agent session in "+original+": it is the filesystem root" {
				t.Fatalf("real inject-session did not use captured raw source TMPDIR: %s", w.Body.String())
			}
			// Explicit request CWD has priority, so this must pass CWD admission and
			// reach the real registry's unknown-provider error, still before execution.
			w = call(t, f.app.handler, "POST", route, body(&safe), token, nil)
			status(t, w, 400)
			if !strings.Contains(w.Body.String(), "unknown provider '"+unavailable+"'") {
				t.Fatal(w.Body.String())
			}
			storyCWD := &safe
			if _, err = repo.UpdateStory(context.Background(), story.ID, productrepo.StoryPatch{CWD: &storyCWD}); err != nil {
				t.Fatal(err)
			}
			w = call(t, f.app.handler, "POST", route, body(nil), token, nil)
			status(t, w, 400)
			if !strings.Contains(w.Body.String(), "unknown provider '"+unavailable+"'") {
				t.Fatal(w.Body.String())
			}
			if f.app.sessions.LiveCount() != 0 {
				t.Fatal("admission fixture started a provider")
			}
			section := "inject"
			if rows, e := repo.ListEvents(context.Background(), story.ID, &section); e != nil || len(rows) != 0 {
				t.Fatal("failed admission emitted inject success", rows, e)
			}
		})
	}
}
