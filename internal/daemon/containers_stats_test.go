//go:build darwin || linux

package daemon

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"otto/internal/access"
	"otto/internal/spa"
	"otto/internal/state"
)

const containerStatsFixtureRaw = `{
	"read":" 2026-12-05T00:00:00Z ",
	"cpu_stats":{"system_cpu_usage":1600,"online_cpus":2,"cpu_usage":{"total_usage":220}},
	"precpu_stats":{"system_cpu_usage":1500,"cpu_usage":{"total_usage":200}},
	"memory_stats":{"usage":900,"limit":2000,"stats":{"inactive_file":100,"cache":200}},
	"networks":{"eth0":{"rx_bytes":18446744073709551610,"tx_bytes":7},"eth1":{"rx_bytes":20,"tx_bytes":12}},
	"blkio_stats":{"io_service_bytes_recursive":[{"op":"Read","value":9},{"op":" WRITE ","value":11}]},
	"pids_stats":{"current":3}
}`
const containerStatsFixtureWire = `{"container_id":"app:edge","read_at":"2026-12-05T00:00:00Z","cpu_percent":40.0,"memory_usage_bytes":800,"memory_limit_bytes":2000,"memory_percent":40.0,"net_rx_bytes":18446744073709551615,"net_tx_bytes":19,"block_read_bytes":9,"block_write_bytes":11,"pids":3}`

func TestIntegratedContainerStatsSavedContextWorkerFallbackAndID(t *testing.T) {
	if containersInstalledOnly {
		t.Skip("native fallback belongs to the built-in Containers edition")
	}
	engine := startContainerStatsEngine(t)
	plugins := t.TempDir()
	witness := filepath.Join(t.TempDir(), "stats-frames.ndjson")
	installContainerNetworksFixture(t, plugins, "v0.9.5-rc.19", witness, `{"version":1,"output":`+containerStatsFixtureWire+`}`)
	f := integrated(t, func(store *state.Store, o *BootOptions) {
		writeContainerNetworksSavedContext(t, store, engine.socket)
		o.Environment = append(o.Environment, envFirstPartyPluginDir+"="+plugins)
	})
	viewer, viewToken := seedAccount(t, f, "fixture-container-stats-viewer", false)
	_, denied := seedAccount(t, f, "fixture-container-stats-denied", false)
	grant := func(capability access.Capability) {
		t.Helper()
		if err := f.app.grants.SetGrants(context.Background(), viewer.ID,
			[]access.Grant{{Feature: access.Containers, Capability: capability}}); err != nil {
			t.Fatal(err)
		}
	}
	grant(access.View)
	read := func(method, id, token string) *httptest.ResponseRecorder {
		t.Helper()
		return call(t, f.app.handler, method, containerListRoute+"/"+id+"/stats", "", token, nil)
	}
	status(t, read(http.MethodGet, "app%3Aedge", ""), http.StatusUnauthorized)
	status(t, read(http.MethodGet, "app%3Aedge", denied), http.StatusForbidden)
	status(t, read(http.MethodHead, "app%3Aedge", viewToken), http.StatusForbidden)
	invalid := read(http.MethodGet, "-unsafe", viewToken)
	status(t, invalid, http.StatusBadRequest)
	if got := invalid.Body.String(); got != "{\"code\":\"invalid\",\"message\":\"invalid: invalid container id: `-unsafe`\"}" {
		t.Fatalf("validation contract changed: %s", got)
	}
	if _, err := os.Stat(witness); !os.IsNotExist(err) || engine.hits.Load() != 0 {
		t.Fatalf("stats ran before admission: witness=%v engine=%d", err, engine.hits.Load())
	}

	assertContainerReadWire(t, read(http.MethodGet, "app%3Aedge", viewToken), containerStatsFixtureWire)
	wanted := fmt.Sprintf(`{"version":1,"input":{"operation":"stats","socket":%q,"id":"app:edge"}}`+"\n", engine.socket)
	if got, err := os.ReadFile(witness); err != nil || string(got) != wanted || engine.hits.Load() != 0 {
		t.Fatalf("wrong stats worker request: %q %v engine=%d", got, err, engine.hits.Load())
	}

	installContainerNetworksFixture(t, plugins, "v0.9.5-rc.20", witness, `{"version":1,"error":"unsupported Containers worker operation"}`)
	assertContainerReadWire(t, read(http.MethodGet, "app%3Aedge", viewToken), containerStatsFixtureWire)
	assertContainerReadWire(t, read(http.MethodGet, "%20app%3Aedge%20", viewToken),
		strings.Replace(containerStatsFixtureWire, `"app:edge"`, `" app:edge "`, 1))
	if got, err := os.ReadFile(witness); err != nil || string(got) != wanted+wanted || engine.hits.Load() != 2 || engine.native.Load() != 2 {
		t.Fatalf("wrong stats fallback or whitespace dispatch: %q %v engine=%d native=%d", got, err, engine.hits.Load(), engine.native.Load())
	}
	w := read(http.MethodGet, "absent", viewToken)
	status(t, w, http.StatusNotFound)
	if got := w.Body.String(); got != `{"code":"not_found","message":"not found: fixture container absent"}` {
		t.Fatalf("engine status changed: %s", got)
	}
	grant(access.Edit)
	head := read(http.MethodHead, "app%3Aedge", viewToken)
	status(t, head, http.StatusOK)
	if head.Body.Len() != 0 || engine.hits.Load() != 4 || engine.native.Load() != 4 {
		t.Fatalf("HEAD stats response or read count changed: %s engine=%d native=%d", head.Body, engine.hits.Load(), engine.native.Load())
	}
}

func TestIntegratedContainerStatsUsesExactInstalledWorker(t *testing.T) {
	root := os.Getenv("OTTO_TEST_CONTAINERS_ACTIVE_ROOT")
	if root == "" {
		t.Skip("set OTTO_TEST_CONTAINERS_ACTIVE_ROOT to the pinned first-party Containers tree")
	}
	selected, ok := spa.NewFirstPartyPluginUI(root).ResolveActive("containers")
	const sha = "308e2f38f70f52575b41175cade4aba2aa23e09000f525cd026c95075b7b61ef"
	if !ok || selected.Version != "v0.9.5-rc.19" || selected.Worker.SHA256 != sha {
		t.Fatal("fixture requires the exact verified RC.19 Containers worker")
	}
	engine := startContainerStatsEngine(t)
	f := integrated(t, func(store *state.Store, o *BootOptions) {
		writeContainerNetworksSavedContext(t, store, engine.socket)
		o.Environment = append(o.Environment, envFirstPartyPluginDir+"="+root)
	})
	_, token := seedAccount(t, f, "fixture-container-stats-exact-worker", true)
	assertContainerReadWire(t, call(t, f.app.handler, http.MethodGet, containerListRoute+"/app%3Aedge/stats", "", token, nil), containerStatsFixtureWire)
	if engine.hits.Load() != 1 || engine.native.Load() != 0 {
		t.Fatalf("exact Stats worker not selected: engine=%d native=%d", engine.hits.Load(), engine.native.Load())
	}
}

type containerStatsEngineFixture struct {
	socket string
	hits   atomic.Int32
	native atomic.Int32
}

func startContainerStatsEngine(t *testing.T) *containerStatsEngineFixture {
	t.Helper()
	engine := &containerStatsEngineFixture{}
	engine.socket = startPrivateDockerFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		engine.hits.Add(1)
		if r.Close {
			engine.native.Add(1)
		}
		if r.Method != http.MethodGet || r.Host != "localhost" ||
			r.Header.Get("X-Otto-Background") != "1" || r.Header.Get("X-Kiri-Background") != "1" ||
			r.Header.Get("Authorization") != "" {
			http.Error(w, "wrong private engine request", http.StatusBadRequest)
			return
		}
		switch r.URL.RequestURI() {
		case "/v1.47/containers/app%3Aedge/stats?stream=false", "/v1.47/containers/%20app%3Aedge%20/stats?stream=false":
			fmt.Fprint(w, containerStatsFixtureRaw)
		case "/v1.47/containers/absent/stats?stream=false":
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"message":" fixture container absent "}`)
		default:
			http.Error(w, "wrong private engine path", http.StatusBadRequest)
		}
	}))
	return engine
}
