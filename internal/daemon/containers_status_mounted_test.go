//go:build !otto_containers_installed_only && (darwin || linux)

package daemon

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"otto/internal/access"
	"otto/internal/state"
)

func TestMountedContainersStatusUsesSavedUnixEndpoint(t *testing.T) {
	var info, version, ignored atomic.Int32
	var malformedInfo atomic.Bool
	saved := startPrivateDockerFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.RawQuery != "" || r.Header.Get("X-Otto-Background") != "1" || r.Header.Get("X-Kiri-Background") != "1" {
			t.Error("status request lost the ordinary read-only Engine transport")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/v1.47/info":
			info.Add(1)
			if malformedInfo.Load() {
				_, _ = io.WriteString(w, "{")
				return
			}
			_, _ = io.WriteString(w, `{"OperatingSystem":" Kiri ","ServerVersion":"fixture-info","Architecture":"arm64","ContainersRunning":2,"ContainersPaused":1,"Images":7,"MemTotal":9007199254740993,"NCPU":8,"KiriVmAwake":false,"KiriMemoryUsed":0,"UnselectedField":"private-engine-marker"}`)
		case "/v1.47/version":
			version.Add(1)
			_, _ = io.WriteString(w, `{"Version":"fixture-version","ApiVersion":"1.47","Arch":"fallback"}`)
		default:
			t.Errorf("unexpected Engine path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	other := startPrivateDockerFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ignored.Add(1)
		w.WriteHeader(http.StatusTeapot)
	}))
	pluginRoot, fixtureBin := t.TempDir(), t.TempDir()
	cli := filepath.Join(fixtureBin, "docker")
	if err := os.WriteFile(cli, []byte("synthetic metadata only"), 0o700); err != nil {
		t.Fatal(err)
	}
	f := integrated(t, func(store *state.Store, o *BootOptions) {
		writeContainerNetworksSavedContext(t, store, saved)
		o.Environment = append(o.Environment, envFirstPartyPluginDir+"="+pluginRoot,
			"DOCKER_HOST=unix://"+other, "PATH="+fixtureBin)
	})
	viewer, viewToken := seedAccount(t, f, "fixture-container-status-view", false)
	editor, editToken := seedAccount(t, f, "fixture-container-status-edit", false)
	_, deniedToken := seedAccount(t, f, "fixture-container-status-denied", false)
	if err := f.app.grants.SetGrants(t.Context(), viewer.ID, []access.Grant{{Feature: access.Containers, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	if err := f.app.grants.SetGrants(t.Context(), editor.ID, []access.Grant{{Feature: access.Containers, Capability: access.Edit}}); err != nil {
		t.Fatal(err)
	}
	// A request parameter cannot override the saved endpoint or the captured fallback.
	route := "/api/v1/containers/status?socket=" + url.QueryEscape("unix://"+other)
	handler := f.app.handler
	status(t, call(t, handler, http.MethodGet, route, "", "", nil), http.StatusUnauthorized)
	status(t, call(t, handler, http.MethodGet, route, "", deniedToken, nil), http.StatusForbidden)
	status(t, call(t, handler, http.MethodHead, route, "", viewToken, nil), http.StatusForbidden)
	refused := call(t, handler, http.MethodPost, route, "", editToken, nil)
	status(t, refused, http.StatusMethodNotAllowed)
	if refused.Header().Get("Allow") != "GET,HEAD" || info.Load() != 0 || version.Load() != 0 || ignored.Load() != 0 {
		t.Fatal("denied or unsupported status request left the normal admission boundary")
	}

	connected := call(t, handler, http.MethodGet, route, "", viewToken, nil)
	status(t, connected, http.StatusOK)
	savedJSON, _ := json.Marshal(saved)
	cliJSON, _ := json.Marshal(cli)
	want := `{"available":true,"active_context":"fixture-rootless","socket_path":` + string(savedJSON) +
		`,"engine_kind":"kiri","engine_version":"fixture-version","api_version":"1.47","os":"Kiri","arch":"arm64","containers_running":2,"containers_paused":1,"containers_stopped":0,"images_count":7,"mem_total_bytes":9007199254740993,"ncpu":8,"docker_cli_available":true,"docker_cli_path":` +
		string(cliJSON) + `,"vm":{"state":"asleep","cpus":8,"memory_used_bytes":0}}`
	if connected.Body.String() != want {
		t.Fatalf("status response %s, want %s", connected.Body.String(), want)
	}

	head := call(t, handler, http.MethodHead, route, "", editToken, nil)
	status(t, head, http.StatusOK)
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") != connected.Header().Get("Content-Length") {
		t.Fatal("authorized HEAD lost the connected GET headers or wrote a body")
	}

	malformedInfo.Store(true)
	offline := call(t, handler, http.MethodGet, route, "", viewToken, nil)
	status(t, offline, http.StatusOK)
	wantOffline := `{"available":false,"error":"parse Docker /info JSON: invalid JSON","active_context":"fixture-rootless","socket_path":` +
		string(savedJSON) + `,"engine_kind":"unknown","containers_running":0,"containers_paused":0,"containers_stopped":0,"images_count":0,"docker_cli_available":true,"docker_cli_path":` + string(cliJSON) + `}`
	if offline.Body.String() != wantOffline || info.Load() != 3 || version.Load() != 3 || ignored.Load() != 0 {
		t.Fatalf("offline response or fixed Engine requests changed: %s; info=%d version=%d ignored=%d", offline.Body, info.Load(), version.Load(), ignored.Load())
	}
}
