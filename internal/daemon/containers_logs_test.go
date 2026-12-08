//go:build darwin || linux

package daemon

import (
	"context"
	"encoding/binary"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"otto/internal/access"
	"otto/internal/spa"
	"otto/internal/state"
)

const containerLogsFixtureWire = `{"container_id":"app:edge","lines":[{"stream":"stdout","timestamp":"1970-01-01T00:00:43.123Z","text":"first"},{"stream":"stderr","timestamp":"1970-01-01T01:00:44+01:00","text":"second"}],"truncated":false,"next_since":44,"boundary_unknown":false}`
const containerLogsFixtureQuery = "?tail=2&since=42&timestamps=true"

func TestIntegratedContainerLogsSavedContextWorkerFallbackAndQuery(t *testing.T) {
	if containersInstalledOnly {
		t.Skip("native fallback belongs to the built-in Containers edition")
	}
	engine := startContainerLogsEngine(t)
	plugins := t.TempDir()
	witness := filepath.Join(t.TempDir(), "logs-frames.ndjson")
	installContainerNetworksFixture(t, plugins, "v0.9.5-rc.19", witness, `{"version":1,"output":`+containerLogsFixtureWire+`}`)
	f := integrated(t, func(store *state.Store, o *BootOptions) {
		writeContainerNetworksSavedContext(t, store, engine.socket)
		o.Environment = append(o.Environment, envFirstPartyPluginDir+"="+plugins)
	})
	viewer, token := seedAccount(t, f, "fixture-container-logs-viewer", false)
	_, denied := seedAccount(t, f, "fixture-container-logs-denied", false)
	grant := func(capability access.Capability) {
		t.Helper()
		if err := f.app.grants.SetGrants(context.Background(), viewer.ID,
			[]access.Grant{{Feature: access.Containers, Capability: capability}}); err != nil {
			t.Fatal(err)
		}
	}
	grant(access.View)
	route := containerListRoute + "/app%3Aedge/logs"
	read := func(method, query, credential string) *httptest.ResponseRecorder {
		t.Helper()
		return call(t, f.app.handler, method, route+query, "", credential, nil)
	}
	status(t, read(http.MethodGet, "", ""), http.StatusUnauthorized)
	status(t, read(http.MethodGet, "?tail=no", denied), http.StatusForbidden)
	status(t, read(http.MethodHead, "", token), http.StatusForbidden)
	for _, query := range []string{"?since=-1", "?since=1&since=2", "?tail=4294967296", "?timestamps=1"} {
		status(t, read(http.MethodGet, query, token), http.StatusBadRequest)
	}
	if _, err := os.Stat(witness); !os.IsNotExist(err) || engine.hits.Load() != 0 {
		t.Fatalf("logs dispatched before admission: witness=%v engine=%d", err, engine.hits.Load())
	}

	assertContainerReadWire(t, read(http.MethodGet, containerLogsFixtureQuery, token), containerLogsFixtureWire)
	want := fmt.Sprintf(`{"version":1,"input":{"operation":"logs","socket":%q,"id":"app:edge","tail":2,"since":42,"timestamps":true}}`+"\n", engine.socket)
	if frame, err := os.ReadFile(witness); err != nil || string(frame) != want || engine.hits.Load() != 0 {
		t.Fatalf("unexpected logs worker dispatch: %q %v engine=%d", frame, err, engine.hits.Load())
	}

	installContainerNetworksFixture(t, plugins, "v0.9.5-rc.20", witness, `{"version":1,"error":"unsupported Containers worker operation"}`)
	assertContainerReadWire(t, read(http.MethodGet, containerLogsFixtureQuery, token), containerLogsFixtureWire)
	grant(access.Edit)
	head := read(http.MethodHead, containerLogsFixtureQuery, token)
	status(t, head, http.StatusOK)
	if frame, err := os.ReadFile(witness); err != nil || string(frame) != want+want+want ||
		head.Body.Len() != 0 || engine.hits.Load() != 2 || engine.native.Load() != 2 {
		t.Fatalf("wrong logs fallback: %q %v body=%q engine=%d native=%d", frame, err, head.Body, engine.hits.Load(), engine.native.Load())
	}
}

func TestIntegratedContainerLogsUsesExactInstalledWorker(t *testing.T) {
	root := os.Getenv("OTTO_TEST_CONTAINERS_ACTIVE_ROOT")
	if root == "" {
		t.Skip("set OTTO_TEST_CONTAINERS_ACTIVE_ROOT to the pinned first-party Containers tree")
	}
	selected, ok := spa.NewFirstPartyPluginUI(root).ResolveActive("containers")
	const sha = "308e2f38f70f52575b41175cade4aba2aa23e09000f525cd026c95075b7b61ef"
	if !ok || selected.Version != "v0.9.5-rc.19" || selected.Worker.SHA256 != sha {
		t.Fatal("fixture requires the exact verified RC.19 Containers worker")
	}

	engine := startContainerLogsEngine(t)
	f := integrated(t, func(store *state.Store, o *BootOptions) {
		writeContainerNetworksSavedContext(t, store, engine.socket)
		o.Environment = append(o.Environment, envFirstPartyPluginDir+"="+root)
	})
	_, token := seedAccount(t, f, "fixture-container-logs-exact-worker", true)
	path := containerListRoute + "/app%3Aedge/logs" + containerLogsFixtureQuery
	assertContainerReadWire(t, call(t, f.app.handler, http.MethodGet, path, "", token, nil), containerLogsFixtureWire)
	if engine.hits.Load() != 1 || engine.native.Load() != 0 {
		t.Fatalf("exact Logs worker not selected: engine=%d native=%d", engine.hits.Load(), engine.native.Load())
	}
}

type containerLogsEngineFixture struct {
	socket string
	hits   atomic.Int32
	native atomic.Int32
}

func startContainerLogsEngine(t *testing.T) *containerLogsEngineFixture {
	t.Helper()
	engine := &containerLogsEngineFixture{}
	engine.socket = startPrivateDockerFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		engine.hits.Add(1)
		if r.Close {
			engine.native.Add(1)
		}
		const expected = "/v1.47/containers/app%3Aedge/logs?stdout=true&stderr=true&tail=3&timestamps=true&since=42"
		if r.Method != http.MethodGet || r.Host != "localhost" || r.URL.RequestURI() != expected ||
			r.Header.Get("X-Otto-Background") != "1" || r.Header.Get("X-Kiri-Background") != "1" ||
			r.Header.Get("Authorization") != "" {
			http.Error(w, "wrong private engine request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/vnd.docker.raw-stream")
		_, _ = w.Write(containerLogFixtureFrame(1, "1970-01-01T00:00:43.123Z first\n"))
		_, _ = w.Write(containerLogFixtureFrame(2, "1970-01-01T01:00:44+01:00 second\n"))
	}))
	return engine
}

func containerLogFixtureFrame(stream byte, text string) []byte {
	frame := make([]byte, 8, 8+len(text))
	frame[0] = stream
	binary.BigEndian.PutUint32(frame[4:], uint32(len(text)))
	return append(frame, text...)
}
