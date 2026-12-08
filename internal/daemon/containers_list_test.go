//go:build darwin || linux

package daemon

import (
	"context"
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

const containerListRunningRaw = `{"Id":"sha256:111111111111aaa","Names":[" /api "],"Image":" nginx ","ImageID":" image-1 ","Command":" run ","Created":1,"State":" Running ","Status":" Up (health: starting) ","Ports":[{"IP":" 127.0.0.1 ","PrivatePort":80,"PublicPort":8043,"Type":"TCP"},{"IP":"::","PrivatePort":80,"PublicPort":8043,"Type":"TCP"}],"Labels":{"com.docker.compose.project":"fixture","com.docker.compose.project.working_dir":"/fixture","com.docker.compose.service":"api"},"NetworkSettings":{"Networks":{"z":{},"a":null}},"Mounts":[{}]}`
const containerListExitedRaw = `{"Id":"2222","Names":null,"Created":2,"State":"exited","Labels":{"com.docker.compose.project":"fixture"},"Ports":null,"NetworkSettings":null}`
const containerListRunningWire = `{"id":"sha256:111111111111aaa","short_id":"111111111111","name":"api","image":"nginx","image_id":"image-1","command":"run","created":1,"state":"running","status":"Up (health: starting)","health":"starting","compose_project":"fixture","compose_service":"api","ports":[{"ip":"127.0.0.1","private_port":80,"public_port":8043,"protocol":"TCP","url":"http://localhost:8043"}],"labels":{"com.docker.compose.project":"fixture","com.docker.compose.project.working_dir":"/fixture","com.docker.compose.service":"api"},"networks":["a","z"],"mounts_count":1}`
const containerListExitedWire = `{"id":"2222","short_id":"2222","name":"2222","image":"","image_id":"","command":"","created":2,"state":"exited","status":"","compose_project":"fixture","ports":[],"labels":{"com.docker.compose.project":"fixture"},"networks":[],"mounts_count":0}`
const containerListRunningOnly = `{"containers":[` + containerListRunningWire + `],"stacks":[{"project":"fixture","working_dir":"/fixture","running":1,"total":1,"container_ids":["sha256:111111111111aaa"]}],"truncated":false}`
const containerListAllWire = `{"containers":[` + containerListRunningWire + "," + containerListExitedWire + `],"stacks":[{"project":"fixture","working_dir":"/fixture","running":1,"total":2,"container_ids":["sha256:111111111111aaa","2222"]}],"truncated":false}`

func TestIntegratedContainerListSavedContextWorkerFallbackAndQuery(t *testing.T) {
	if containersInstalledOnly {
		t.Skip("native fallback belongs to the built-in Containers edition")
	}
	plugins := t.TempDir()
	witness := filepath.Join(t.TempDir(), "list-frames.ndjson")
	installContainerNetworksFixture(t, plugins, "v0.9.5-rc.19", witness, `{"version":1,"output":`+containerListRunningOnly+`}`)
	engine := startContainerListEngine(t)
	f := integrated(t, func(store *state.Store, o *BootOptions) {
		writeContainerNetworksSavedContext(t, store, engine.socket)
		o.Environment = append(o.Environment, envFirstPartyPluginDir+"="+plugins)
	})
	viewer, viewToken := seedAccount(t, f, "fixture-container-list-viewer", false)
	_, denied := seedAccount(t, f, "fixture-container-list-denied", false)
	grant := func(capability access.Capability) {
		t.Helper()
		if err := f.app.grants.SetGrants(context.Background(), viewer.ID,
			[]access.Grant{{Feature: access.Containers, Capability: capability}}); err != nil {
			t.Fatal(err)
		}
	}
	grant(access.View)
	request := func(method, suffix, token string) *httptest.ResponseRecorder {
		t.Helper()
		return call(t, f.app.handler, method, containerListRoute+suffix, "", token, nil)
	}
	status(t, request(http.MethodGet, "?all=no", ""), http.StatusUnauthorized)
	status(t, request(http.MethodGet, "?all=no", denied), http.StatusForbidden)
	status(t, request(http.MethodHead, "", viewToken), http.StatusForbidden)
	w := request(http.MethodGet, "?all=no", viewToken)
	status(t, w, http.StatusBadRequest)
	if got := w.Body.String(); got != "Failed to deserialize query string: all: provided string was not `true` or `false`" {
		t.Fatalf("unexpected query rejection: %s", got)
	}
	w = request(http.MethodGet, "?all=true&%61ll=false", viewToken)
	status(t, w, http.StatusBadRequest)
	if got := w.Body.String(); got != "Failed to deserialize query string: duplicate field `all`" {
		t.Fatalf("unexpected duplicate query rejection: %s", got)
	}
	if _, err := os.Stat(witness); !os.IsNotExist(err) || engine.hits.Load() != 0 {
		t.Fatalf("list ran before admission: witness=%v engine=%d", err, engine.hits.Load())
	}

	assertContainerReadWire(t, request(http.MethodGet, "?all=false&socket=ignored", viewToken), containerListRunningOnly)
	wantFalse := fmt.Sprintf(`{"version":1,"input":{"operation":"list","socket":%q,"all":false}}`+"\n", engine.socket)
	wantTrue := fmt.Sprintf(`{"version":1,"input":{"operation":"list","socket":%q,"all":true}}`+"\n", engine.socket)
	if got, err := os.ReadFile(witness); err != nil || string(got) != wantFalse || engine.hits.Load() != 0 {
		t.Fatalf("wrong list worker dispatch: %q %v engine=%d", got, err, engine.hits.Load())
	}

	installContainerNetworksFixture(t, plugins, "v0.9.5-rc.20", witness, `{"version":1,"error":"unsupported Containers worker operation"}`)
	assertContainerReadWire(t, request(http.MethodGet, "?all=false", viewToken), containerListRunningOnly)
	assertContainerReadWire(t, request(http.MethodGet, "", viewToken), containerListAllWire)
	grant(access.Edit)
	w = request(http.MethodHead, "", viewToken)
	status(t, w, http.StatusOK)
	if w.Body.Len() != 0 {
		t.Fatalf("HEAD emitted a response body: %s", w.Body)
	}
	if got, err := os.ReadFile(witness); err != nil || string(got) != wantFalse+wantFalse+wantTrue+wantTrue ||
		engine.hits.Load() != 3 || engine.native.Load() != 3 || engine.all.Load() != 2 {
		t.Fatalf("wrong fallback or query mapping: witness=%q %v engine=%d native=%d all=%d",
			got, err, engine.hits.Load(), engine.native.Load(), engine.all.Load())
	}
}

func TestIntegratedContainerListUsesExactInstalledWorker(t *testing.T) {
	root := os.Getenv("OTTO_TEST_CONTAINERS_ACTIVE_ROOT")
	if root == "" {
		t.Skip("set OTTO_TEST_CONTAINERS_ACTIVE_ROOT to the pinned first-party Containers tree")
	}
	selected, ok := spa.NewFirstPartyPluginUI(root).ResolveActive("containers")
	const sha = "308e2f38f70f52575b41175cade4aba2aa23e09000f525cd026c95075b7b61ef"
	if !ok || selected.Version != "v0.9.5-rc.19" || selected.Worker.SHA256 != sha {
		t.Fatal("fixture requires the exact verified RC.19 Containers worker")
	}
	engine := startContainerListEngine(t)
	for _, test := range []struct {
		name, pluginRoot string
		native           int32
	}{
		{"host_fallback_without_package", t.TempDir(), 2},
		{"selected_rc19", root, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			if containersInstalledOnly && test.native != 0 {
				t.Skip("native fallback belongs to the built-in Containers edition")
			}
			before, beforeNative, beforeAll := engine.hits.Load(), engine.native.Load(), engine.all.Load()
			f := integrated(t, func(store *state.Store, o *BootOptions) {
				writeContainerNetworksSavedContext(t, store, engine.socket)
				o.Environment = append(o.Environment, envFirstPartyPluginDir+"="+test.pluginRoot)
			})
			_, token := seedAccount(t, f, "fixture-container-list-exact-worker", true)
			assertContainerReadWire(t, call(t, f.app.handler, http.MethodGet, containerListRoute, "", token, nil), containerListAllWire)
			assertContainerReadWire(t, call(t, f.app.handler, http.MethodGet, containerListRoute+"?all=false", "", token, nil), containerListRunningOnly)
			if engine.hits.Load()-before != 2 || engine.native.Load()-beforeNative != test.native || engine.all.Load()-beforeAll != 1 {
				t.Fatalf("wrong exact-worker attribution: total=%d native=%d all=%d",
					engine.hits.Load()-before, engine.native.Load()-beforeNative, engine.all.Load()-beforeAll)
			}
		})
	}
}

func assertContainerReadWire(t *testing.T, w *httptest.ResponseRecorder, expected string) {
	t.Helper()
	status(t, w, http.StatusOK)
	if got := w.Body.String(); got != expected {
		t.Fatalf("Containers read shape changed\n got: %s\nwant: %s", got, expected)
	}
}

type containerListEngineFixture struct {
	socket string
	hits   atomic.Int32
	native atomic.Int32
	all    atomic.Int32
}

func startContainerListEngine(t *testing.T) *containerListEngineFixture {
	t.Helper()
	engine := &containerListEngineFixture{}
	engine.socket = startPrivateDockerFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		engine.hits.Add(1)
		if r.Close {
			engine.native.Add(1)
		}
		if r.Method != http.MethodGet || r.URL.Path != "/v1.47/containers/json" || r.Host != "localhost" ||
			r.Header.Get("X-Otto-Background") != "1" || r.Header.Get("X-Kiri-Background") != "1" ||
			r.Header.Get("Authorization") != "" {
			http.Error(w, "wrong private engine request", http.StatusBadRequest)
			return
		}
		switch r.URL.RawQuery {
		case "all=true":
			engine.all.Add(1)
			fmt.Fprint(w, "["+containerListExitedRaw+","+containerListRunningRaw+"]")
		case "all=false":
			fmt.Fprint(w, "["+containerListRunningRaw+"]")
		default:
			http.Error(w, "wrong private engine query", http.StatusBadRequest)
		}
	}))
	return engine
}
