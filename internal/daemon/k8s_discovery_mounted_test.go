//go:build darwin || linux

package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/k8s"
	"otto/internal/spa"
	"otto/internal/state"
	"otto/internal/telemetry"
)

const discoveryFixtureConfig = `{
  "current-context":"α",
  "clusters":[
    {"name":"blue","cluster":{"server":"http://127.0.0.1:1/first"}},
    {"name":"edge","cluster":{"server":"http://127.0.0.1:1/edge"}},
    {"name":"blue","cluster":{"server":"http://127.0.0.1:1/last?fixture=server-credential"}},
    {"name":"blue","cluster":{"server":false}},
    {"name":"missing","cluster":{"server":null}}
  ],
  "contexts":[
    {"name":"α","context":{"cluster":"blue","namespace":"","user":"host-user-a"}},
    {"name":12},
    {"name":"β","context":{"cluster":"missing","user":true}},
    {"name":"γ","context":{"cluster":"edge","namespace":"host-namespace-c","user":"host-user-c"}}
  ],
  "users":[{"name":"host-user-a","user":{"token":"host-token","client-key-data":"host-key","exec":{"command":"never-execute-fixture"}}}]
}`
const discoveryFixtureExtra = `{"contexts":[{"name":"","context":{"user":"host-user-extra"}}]}`

type discoveryKubeconfigFixture struct {
	mu    sync.Mutex
	files map[string]string
	calls []string
}

func (f *discoveryKubeconfigFixture) Execute(_ context.Context, inv k8s.Invocation) (k8s.CLIOutput, error) {
	if len(inv.Args) != 6 || inv.Args[0] != "--kubeconfig" ||
		!reflect.DeepEqual(inv.Args[2:], []string{"config", "view", "-o", "json"}) ||
		inv.Program != "kubectl" || len(inv.Env) != 0 || len(inv.Stdin) != 0 || inv.Timeout != 15*time.Second {
		return k8s.CLIOutput{}, fmt.Errorf("unexpected fixture kubectl invocation")
	}
	path := inv.Args[1]
	value, ok := f.files[path]
	if !ok {
		return k8s.CLIOutput{}, fmt.Errorf("unexpected fixture kubeconfig path")
	}
	f.mu.Lock()
	f.calls = append(f.calls, path)
	f.mu.Unlock()
	return k8s.CLIOutput{Stdout: value}, nil
}

func discoveryFixtureFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	const content = "apiVersion: v1\nkind: Config\nclusters: []\nusers: []\ncontexts: []\n"
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func mountedDiscovery(t *testing.T, home, root, extra string, enabled bool, workerStatus string) {
	t.Helper()
	ctx := context.Background()
	main := filepath.Join(home, ".kube", "config")
	discoveryFixtureFile(t, main)
	discoveryFixtureFile(t, extra)
	fake := &discoveryKubeconfigFixture{files: map[string]string{
		main: discoveryFixtureConfig, extra: discoveryFixtureExtra,
	}}
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		locator := &k8s.ToolLocator{Home: &home, SystemBins: []string{}}
		emptyPath := filepath.Join(home, "bin")
		locator.Path = &emptyPath
		o.Home = func() (string, bool) { return home, true }
		o.Environment = append(o.Environment, envFirstPartyPluginDir+"="+root)
		if enabled {
			o.Environment = append(o.Environment, k8sDiscoveryWorkerSwitch+"=1")
		}
		o.k8sProjectionAttempt = beginMountedK8sProjectionAttempt
		o.Kubernetes = &KubernetesAdapters{
			Environment: []string{"HOME=" + home, "PATH=" + emptyPath,
				"KUBECONFIG=" + main + string(os.PathListSeparator) + extra},
			Executor: fake, Locator: locator,
		}
	})
	owner, rootToken := seedAccount(t, f, "discover-context-owner", true)
	viewer, viewerToken := seedAccount(t, f, "discover-context-viewer", false)
	if err := access.NewGrantsRepo(f.store).SetGrants(ctx, viewer.ID,
		[]access.Grant{{Feature: access.Kubernetes, Capability: access.Admin}}); err != nil {
		t.Fatal(err)
	}
	mcp, err := auth.New(f.store).IssueMCPToken(ctx, owner.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	sink := &savedPlannerTraceSink{enabled: true}
	parent := telemetry.NewSpanRecord("http.get.k8s.discover", "kubernetes", 0)
	trace := func(r *http.Request) { *r = *r.WithContext(telemetry.Scope(r.Context(), sink, parent)) }
	const route = "/api/v1/k8s/discover"
	status(t, call(t, f.app.handler, http.MethodGet, route, "", "", trace), http.StatusUnauthorized)
	status(t, call(t, f.app.handler, http.MethodGet, route, "", viewerToken, trace), http.StatusForbidden)
	status(t, call(t, f.app.handler, http.MethodGet, route, "", mcp, trace), http.StatusForbidden)
	fake.mu.Lock()
	deniedCalls := len(fake.calls)
	fake.mu.Unlock()
	if deniedCalls != 0 || len(sink.spans) != 0 {
		t.Fatal("denied request reached the kubeconfig or the worker")
	}

	reply := call(t, f.app.handler, http.MethodGet, route, "", rootToken, trace)
	status(t, reply, http.StatusOK)
	want := map[string]any{"contexts": []any{
		map[string]any{"name": "α", "cluster": "blue", "user": "host-user-a", "namespace": "",
			"kubeconfig_path": main, "server": "http://127.0.0.1:1/last?fixture=server-credential", "current": true},
		map[string]any{"name": "β", "cluster": "missing", "user": "", "kubeconfig_path": main, "current": false},
		map[string]any{"name": "γ", "cluster": "edge", "user": "host-user-c", "namespace": "host-namespace-c",
			"kubeconfig_path": main, "server": "http://127.0.0.1:1/edge", "current": false},
		map[string]any{"name": "", "cluster": "", "user": "host-user-extra", "kubeconfig_path": extra, "current": true},
	}}
	if got := jsonBody(t, reply); !reflect.DeepEqual(got, want) {
		t.Fatalf("discovered fields, order or optional values differ\nwant=%#v\ngot=%#v", want, got)
	}
	fake.mu.Lock()
	calls := append([]string(nil), fake.calls...)
	fake.mu.Unlock()
	if !reflect.DeepEqual(calls, []string{main, extra}) {
		t.Fatalf("discovery changed kubeconfig order, dedup or retry: %v", calls)
	}
	seen := 0
	for _, span := range sink.spans {
		if span.Name == "plugin.kubernetes.discover_contexts" {
			seen++
			if span.Status != workerStatus || len(span.Attributes) != 0 || span.TraceID != parent.TraceID {
				t.Fatalf("wrong pinned context worker attribution: %+v", span)
			}
		}
	}
	wantSpans := 0
	if workerStatus != "" {
		wantSpans = 2
	}
	if seen != wantSpans {
		t.Fatalf("got %d context projection invocations; want %d", seen, wantSpans)
	}
}

func TestIntegratedKubernetesDiscoverPrivateProjection(t *testing.T) {
	root := t.TempDir()
	witness := filepath.Join(t.TempDir(), "worker-input.ndjson")
	program := `#!/bin/sh
IFS= read -r frame || exit 1
printf '%s\n' "$frame" >> @WITNESS@
case "$frame" in
  *'"name":"α"'*) printf '%s\n' '{"version":1,"output":[{"current":true,"server_index":2},{"current":false,"server_index":-1},{"current":false,"server_index":1}]}' ;;
  *) printf '%s\n' '{"version":1,"output":[{"current":true,"server_index":-1}]}' ;;
esac
`
	program = strings.ReplaceAll(program, "@WITNESS@", "'"+strings.ReplaceAll(witness, "'", "'\\''")+"'")
	installK8sDiscoveryFixture(t, root, []byte(program))
	mountedDiscovery(t, t.TempDir(), root, filepath.Join(t.TempDir(), "alternate"), true, "ok")
	frame, err := os.ReadFile(witness)
	const want = `{"version":1,"input":{"operation":"discover_contexts","context_discovery":{"current":"α","contexts":[{"name":"α","cluster":"blue"},{"name":"β","cluster":"missing"},{"name":"γ","cluster":"edge"}],"cluster_names":["blue","edge","blue"]}}}` + "\n" +
		`{"version":1,"input":{"operation":"discover_contexts","context_discovery":{"current":"","contexts":[{"name":"","cluster":""}],"cluster_names":[]}}}` + "\n"
	if err != nil || string(frame) != want {
		t.Fatalf("worker must see exactly the admitted keys, with no user, credentials, URL or path: %v", err)
	}
}

func TestIntegratedKubernetesDiscoverExactInstalledWorkers(t *testing.T) {
	legacy, candidate := os.Getenv("OTTO_K8S_TEST_LEGACY_ACTIVE"), os.Getenv("OTTO_K8S_TEST_CANDIDATE_ACTIVE")
	candidateSHA := os.Getenv("OTTO_K8S_TEST_CANDIDATE_SHA256")
	if legacy == "" || candidate == "" || candidateSHA == "" {
		t.Skip("set the separately verified legacy and candidate Kubernetes activations")
	}
	const legacySHA = "80cd64a4b9d09f478029c75a61a4b4c2eb880904e60923e04e0f4be7a813abea"
	if legacy == candidate || legacySHA == candidateSHA {
		t.Fatal("the legacy and candidate pin must differ")
	}
	for root, sha := range map[string]string{legacy: legacySHA, candidate: candidateSHA} {
		pkg, ok := spa.NewFirstPartyPluginUI(root).ResolveActive("kubernetes")
		if !ok || pkg.Worker.SHA256 != sha {
			t.Fatal("fixture package pin does not verify")
		}
	}
	for _, arm := range []struct {
		name, root, span string
		enabled          bool
	}{
		{"default", candidate, "", false},
		{"older-worker", legacy, "error", true},
		{"candidate", candidate, "ok", true},
	} {
		t.Run(arm.name, func(t *testing.T) {
			mountedDiscovery(t, t.TempDir(), arm.root, filepath.Join(t.TempDir(), "alternate"), arm.enabled, arm.span)
		})
	}
}

func installK8sDiscoveryFixture(t *testing.T, root string, program []byte) {
	t.Helper()
	digest := sha256HexBytes(program)
	version := "v0.9.5+source." + digest[:12]
	writeVerifiedWorkerPackage(t, root, "kubernetes", version)
	base := filepath.Join(root, "kubernetes")
	dir := filepath.Join(base, "versions", version)
	asset := fmt.Sprintf("otto-plugin-kubernetes-%s-%s", runtime.GOOS, runtime.GOARCH)
	if err := os.WriteFile(filepath.Join(dir, asset), program, 0700); err != nil {
		t.Fatal(err)
	}
	update := func(file string, edit func(map[string]any)) string {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var object map[string]any
		if err := json.Unmarshal(data, &object); err != nil {
			t.Fatal(err)
		}
		edit(object)
		data, err = json.Marshal(object)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
		return sha256HexBytes(data)
	}
	const entry = "kubernetes.mjs"
	entryBody := []byte("export default function FakeKubernetes() {}")
	ui := filepath.Join(dir, "ui")
	if err := os.WriteFile(filepath.Join(ui, entry), entryBody, 0600); err != nil {
		t.Fatal(err)
	}
	uiManifest := update(filepath.Join(ui, "manifest.json"), func(value map[string]any) {
		value["assets"] = map[string]string{entry: sha256HexBytes(entryBody)}
	})
	manifest := update(filepath.Join(dir, "otto-plugin.json"), func(value map[string]any) {
		value["executable"].(map[string]any)["sha256"] = digest
		value["ui"].(map[string]any)["sha256"] = uiManifest
	})
	update(filepath.Join(base, "active.json"), func(value map[string]any) {
		value["sha256"] = digest
		value["package"].(map[string]any)["sha256"] = manifest
	})
	selected, ok := spa.NewFirstPartyPluginUI(root).ResolveActive("kubernetes")
	if !ok || selected.Worker.SHA256 != digest {
		t.Fatal("synthetic Kubernetes package does not verify")
	}
}
