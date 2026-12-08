//go:build darwin && arm64

package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"otto/internal/auth"
	"otto/internal/state"
)

// The two package roots carry the actual rc.1 manifest and assets. A selected
// planner may run, but the injected preparation always produces no process.
func TestMountedSavedThreadWorkerOnlyActivation(t *testing.T) {
	if os.Getenv("OTTO_TEST_SAVED_THREAD_ACTIVATION") != "1" {
		t.Skip("requires the assigned provider-free activation gate")
	}
	const entry = "/first-party-plugins/threads/v0.9.6-rc.1/ui/threads.mjs"
	const entrySHA = "41bd033d9bac6e4e033f621f20fa45b466e43bcbfa534c55935daac8f6a0d418"
	const session = "/api/v1/runtime-sessions/retained"
	cases := []string{
		"/api/v1/runtime-sessions",
		session,
		session + "/events?after_sequence=0&tail_turns=1&max_lines=100&compact=true",
		session + "/events?before_turn_ordinal=2&limit_turns=1&max_lines=100&compact=true",
		session + "/events?after_sequence=500&tail_turns=1",
	}
	ctx := context.Background()
	dir := t.TempDir()
	ws := filepath.Join(dir, "workspace")
	if err := os.Mkdir(ws, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "otto.db")
	ledger := seedSavedWorkerContinuation(t, path, ws)
	store, err := state.OpenExistingProfile(ctx, path, state.ExistingRelease0710)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	tokens := auth.New(store)
	owner, err := tokens.Issue(ctx, "owner")
	if err != nil {
		t.Fatal(err)
	}
	other, err := tokens.Issue(ctx, "other")
	if err != nil {
		t.Fatal(err)
	}
	var baseline map[string][]byte
	for _, arm := range []struct {
		name, rootEnv, digest, problem string
		prepare                        int32
	}{
		{"legacy", "OTTO_TEST_THREADS_LEGACY_ACTIVE", savedPackageOldSHA,
			"selected Threads worker does not support Codex resume planning", 0},
		{"cumulative", "OTTO_TEST_THREADS_CUMULATIVE_ACTIVE", savedPackageCandidateSHA,
			"structured Codex transport could not be prepared", 1},
	} {
		t.Run(arm.name, func(t *testing.T) {
			selection := os.Getenv(arm.rootEnv)
			if !filepath.IsAbs(selection) {
				t.Fatalf("missing private %s", arm.rootEnv)
			}
			worker := filepath.Join(selection, "threads", "versions", "v0.9.6-rc.1", "otto-plugin-threads-darwin-arm64")
			data, err := os.ReadFile(worker)
			sum := sha256.Sum256(data)
			if err != nil || hex.EncodeToString(sum[:]) != arm.digest {
				t.Fatal("selected worker does not match this arm")
			}

			options := privateFixtureBootOptions(t)
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = listener.Close() })
			options.apiOrigin = "http://" + listener.Addr().String()
			options.Environment = append(options.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+selection)
			var prepare atomic.Int32
			options.SavedThreadPackage = &SavedThreadPackageOptions{TempDir: dir, PrepareCodex: func(_ context.Context, routing SavedThreadResume) (PreparedSavedCodex, error) {
				if routing.ID != "retained" || routing.NativeThreadID != "fake-th-saved" || routing.Owner != "owner" ||
					routing.Workspace != "ws" || routing.CWD != ws || routing.Model != "fake-model" {
					t.Error("planner accepted a different stored identity")
				}
				prepare.Add(1)
				return PreparedSavedCodex{}, errors.New("provider-free activation witness")
			}}
			app, err := newApplication(ctx, store, options)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(app.Close)
			ui := call(t, app.handler, http.MethodGet, entry, "", "", nil)
			status(t, ui, http.StatusOK)
			bodyHash := sha256.Sum256(ui.Body.Bytes())
			if hex.EncodeToString(bodyHash[:]) != entrySHA {
				t.Fatal("mounted entry changed")
			}

			current := make(map[string][]byte)
			for _, route := range cases {
				response := call(t, app.handler, http.MethodGet, route, "", owner, nil)
				status(t, response, http.StatusOK)
				current[route] = bytes.Clone(response.Body.Bytes())
				if baseline != nil && !bytes.Equal(baseline[route], current[route]) {
					t.Fatalf("worker choice changed response %s", route)
				}
			}
			if baseline == nil {
				baseline = current
			}
			status(t, call(t, app.handler, http.MethodGet, session+"/events?after_sequence=0", "", other, nil), http.StatusForbidden)
			status(t, call(t, app.handler, http.MethodPost, session+"/reopen", "{}", other, nil), http.StatusForbidden)
			if prepare.Load() != 0 {
				t.Fatal("reading or denial attempted preparation")
			}
			attempt := call(t, app.handler, http.MethodPost, session+"/reopen", "{}", owner, nil)
			status(t, attempt, http.StatusConflict)
			if prepare.Load() != arm.prepare || !strings.Contains(attempt.Body.String(), arm.problem) {
				t.Fatalf("planner did not settle at the expected boundary: count %d", prepare.Load())
			}
			for _, route := range cases {
				response := call(t, app.handler, http.MethodGet, route, "", owner, nil)
				status(t, response, http.StatusOK)
				if !bytes.Equal(current[route], response.Body.Bytes()) {
					t.Fatalf("provider-free refusal changed retained view %s", route)
				}
			}
			if mcpReleaseLedgerWitness(t, store.Reader) != ledger {
				t.Fatal("activation changed the migration ledger")
			}
		})
		if t.Failed() {
			return
		}
	}
}
