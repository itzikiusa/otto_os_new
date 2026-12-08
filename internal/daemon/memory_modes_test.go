package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/memory"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSharedMemoryHostSourceConfiguredBackends(t *testing.T) {
	t.Run("remote", func(t *testing.T) {
		f := newNotificationHostFixture(t)
		var calls atomic.Int32
		peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if r.URL.Path != "/api/v1/workspaces/private/memory/search" || r.Header.Get("Authorization") != "Bearer private-member-token" {
				t.Error("actual selected remote request differs", r.URL.Path)
			}
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`[]`))
		}))
		defer peer.Close()
		owned, e := composeMemory(context.Background(), f.store, BootOptions{Environment: []string{"OTTO_MEMORY_REMOTE_URL=" + peer.URL, "OTTO_MEMORY_REMOTE_TOKEN=private-member-token"}})
		if e != nil {
			t.Fatal(e)
		}
		defer owned.Close()
		text := "actual mode"
		hits, e := owned.service.Search(context.Background(), "private", memory.MemoryQuery{Text: &text})
		if e != nil || len(hits) != 0 || calls.Load() != 1 {
			t.Fatal(hits, e, calls.Load())
		}
	})
	for _, suppress := range []bool{false, true} {
		name := "vault"
		if suppress {
			name = "present_empty_remote_suppresses_vault"
		}
		t.Run(name, func(t *testing.T) {
			f := newNotificationHostFixture(t)
			dir := filepath.Join(t.TempDir(), "selected-vault")
			env := []string{"OTTO_MEMORY_VAULT_DIR=" + dir}
			if suppress {
				env = append(env, "OTTO_MEMORY_REMOTE_URL=")
			}
			owned, e := composeMemory(context.Background(), f.store, BootOptions{Environment: env})
			if e != nil {
				t.Fatal(e)
			}
			defer owned.Close()
			actor, err := f.tokens.Authenticate(context.Background(), f.token)
			if err != nil {
				t.Fatal(err)
			}
			ws, err := workspaces.New(f.store).Create(context.Background(), "Memory source fixture", t.TempDir(), actor.EffectiveUser.ID)
			if err != nil {
				t.Fatal(err)
			}
			in := memory.DefaultNewMemory()
			in.Scope = memory.Workspace
			in.Kind = "fact"
			in.Title = "Private host fixture"
			in.Body = "source write-through proof"
			rows, e := owned.service.Save(context.Background(), ws.ID, actor.EffectiveUser.ID, []memory.NewMemory{in})
			if e != nil || len(rows) != 1 {
				t.Fatal(rows, e)
			}
			mirrorDir := filepath.Join(dir, ws.ID)
			files, e := os.ReadDir(mirrorDir)
			if suppress {
				if !os.IsNotExist(e) {
					t.Fatal("suppressed vault activated", e)
				}
				return
			}
			if e != nil || len(files) != 1 {
				t.Fatal(files, e)
			}
			body, e := os.ReadFile(filepath.Join(mirrorDir, files[0].Name()))
			if e != nil || !strings.Contains(string(body), in.Body) {
				t.Fatal("actual vault mirror absent", e)
			}
		})
	}
}
