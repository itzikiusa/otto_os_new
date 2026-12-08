//go:build darwin || linux

package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/k8s"
	"otto/internal/spa"
	"otto/internal/state"
	"otto/internal/telemetry"
	"otto/internal/usage"
)

const currentMonitorEventWorkerOutput = `{"version":1,"output":[{"exit_code":137,"note":"\u003cfixture\u003e","u":18446744073709551615},null]}`
const expectedMonitorEventBody = `[{"actor":"host-only-actor","detail":{"exit_code":137,"note":"<fixture>","u":18446744073709551615},"namespace":"fixture","pod":"host-only-pod"},{"detail":null,"namespace":"fixture"}]`

type monitorEventsMountCase struct {
	root          string
	workerSpan    string
	hasProjection bool
	enabled       bool
	legacyDetail  bool
	oversized     bool
}

func TestIntegratedK8sMonitorEventsPrivateWorker(t *testing.T) {
	for _, tc := range []struct {
		name, reply, span                               string
		selected, supported, enabled, legacy, oversized bool
	}{
		{"missing", "", "", false, false, true, false, false},
		{"installed-switch-off", currentMonitorEventWorkerOutput, "", true, true, false, false, false},
		{"active", currentMonitorEventWorkerOutput, "ok", true, true, true, false, false},
		{"older", `{"version":1,"error":"invalid Kubernetes projection"}`, "error", true, false, true, false, false},
		{"invalid cardinality", `{"version":1,"output":[{}]}`, "error", true, false, true, false, false},
		{"native legacy same rows", `{"version":1,"error":"unsupported Kubernetes monitor event detail batch"}`, "ok", true, true, true, true, false},
		{"oversized rows", `{"version":1,"output":[]}`, "", true, true, true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, witness := t.TempDir(), filepath.Join(t.TempDir(), "wire")
			if tc.selected {
				quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'" }
				program := "#!/bin/sh\nIFS= read -r frame || exit 1\nprintf '%s\\n' \"$frame\" >> " + quote(witness) +
					"\nprintf '%s\\n' " + quote(tc.reply) + "\n"
				installK8sDiscoveryFixture(t, root, []byte(program))
			}
			span := tc.span
			if builtinK8sMonitorEditionDisabled && (tc.name == "installed-switch-off" || tc.oversized) {
				span = "ok"
			}
			mountedK8sMonitorEvents(t, monitorEventsMountCase{root: root, workerSpan: span, hasProjection: tc.supported, enabled: tc.enabled, legacyDetail: tc.legacy, oversized: tc.oversized})
			wire, err := os.ReadFile(witness)
			if span == "" {
				if !os.IsNotExist(err) {
					t.Fatalf("no worker request expected, got %q %v", wire, err)
				}
				return
			}
			if err != nil || strings.Count(string(wire), "\n") != 2 {
				t.Fatalf("one worker frame for GET and one for HEAD: %q, %v", wire, err)
			}
			for _, line := range strings.Split(strings.TrimSpace(string(wire)), "\n") {
				var request monitorEventWorkerRequest
				if err := json.Unmarshal([]byte(line), &request); err != nil || request.Version != 1 || request.Input.Operation != "monitor_event_details" {
					t.Fatal(line, err)
				}
				if tc.oversized {
					if request.Input.Details == nil || len(request.Input.Details) != 0 {
						t.Fatalf("oversized payload crossed the worker boundary: %s", line)
					}
				} else if len(request.Input.Details) != 2 || request.Input.Details[0] != monitorFixtureDetails(tc.legacy, false) || request.Input.Details[1] != "" {
					t.Fatalf("only intended detail columns may cross worker boundary: %s", line)
				}
				if strings.Contains(line, "host-only-") || strings.Contains(line, "fixture-context") {
					t.Fatalf("host-owned row or credentials crossed worker boundary: %s", line)
				}
			}
		})
	}
}

func monitorFixtureDetails(legacy, oversized bool) string {
	switch {
	case legacy:
		return `{"exit_code":137,"note":"\u003cfixture\u003e","u":18446744073709551615}`
	case oversized:
		return `{"exit_code":137,"note":"<fixture>","u":18446744073709551615}` + strings.Repeat(" ", savedCodexPlanLimit)
	default:
		return `{"exit_code":137,"note":"<fixture>","u":18446744073709551615}`
	}
}

func mountedK8sMonitorEvents(t *testing.T, tc monitorEventsMountCase) {
	t.Helper()
	var mu sync.Mutex
	queries := []string{}
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		sql := string(raw)
		if !strings.Contains(sql, "FROM k8s_events") {
			return
		}
		mu.Lock()
		queries = append(queries, sql)
		mu.Unlock()
		encoder := json.NewEncoder(w)
		if err := encoder.Encode(map[string]any{"actor": "host-only-actor", "detail": monitorFixtureDetails(tc.legacyDetail, tc.oversized), "namespace": "fixture", "pod": "host-only-pod"}); err != nil {
			t.Error(err)
		}
		if err := encoder.Encode(map[string]any{"detail": "", "namespace": "fixture"}); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(peer.Close)
	const privateContext = "fixture-context"
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Environment = append(o.Environment, envFirstPartyPluginDir+"="+tc.root)
		if tc.enabled {
			o.Environment = append(o.Environment, k8sMonitorEventWorkerSwitch+"=1")
		}
		o.k8sProjectionAttempt = beginMountedK8sProjectionAttempt
		o.Usage = privateUsageAdapters(o.Home)
		o.Usage.Engine.Locate = func(*string) (string, error) { return "private-clickhouse", nil }
		o.Usage.Engine.ClickHouse = usage.ClickHouseOptions{Starter: usageHostPeerStarter{peer.URL, &usageHostPeerProcess{}}}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := f.app.usage.engine.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}

	owner, rootToken := seedAccount(t, f, "monitor-event-owner", true)
	viewer, token := seedAccount(t, f, "monitor-event-viewer", false)
	created := call(t, f.app.handler, http.MethodPost, "/api/v1/k8s/clusters", fmt.Sprintf(`{"name":"private event fixture","context_name":%q}`, privateContext), rootToken, nil)
	status(t, created, http.StatusCreated)
	var cluster k8s.Cluster
	if err := json.Unmarshal(created.Body.Bytes(), &cluster); err != nil || cluster.ID == "" {
		t.Fatal(cluster, err)
	}
	url := "/api/v1/k8s/clusters/" + cluster.ID + "/monitor/events"
	wanted := url + "?ns=fixture&window=24h&class=k8s_event&workload=fixture-app&limit=2"
	sink := &savedPlannerTraceSink{enabled: true}
	parent := telemetry.NewSpanRecord("http.get.k8s.monitor.events", "kubernetes", 0)
	trace := func(r *http.Request) { *r = *r.WithContext(telemetry.Scope(r.Context(), sink, parent)) }

	status(t, call(t, f.app.handler, http.MethodGet, wanted, "", "", trace), http.StatusUnauthorized)
	status(t, call(t, f.app.handler, http.MethodGet, wanted, "", token, trace), http.StatusForbidden)
	if err := access.NewGrantsRepo(f.store).SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.Kubernetes, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	resource := access.NewResourceAccessRepo(f.store)
	policy, err := resource.GetLivePolicy(ctx, access.K8sCluster, cluster.ID)
	if err != nil {
		t.Fatal(err)
	}
	scope := []string{"namespace:fixture"}
	policy.Mode = access.Enforced
	policy.Rules = []access.AccessRule{
		{ID: core.NewID(), SubjectKind: access.SubjectUser, SubjectID: viewer.ID, Effect: access.Allow, Operations: []string{"discover", "metrics"}, Children: &scope},
	}
	if _, err := resource.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: owner.ID}); err != nil {
		t.Fatal(err)
	}
	mcp, err := auth.New(f.store).IssueMCPToken(ctx, owner.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.app.handler, http.MethodGet, wanted, "", mcp, trace), http.StatusForbidden)
	status(t, call(t, f.app.handler, http.MethodGet, strings.ReplaceAll(wanted, "ns=fixture", "ns=outside"), "", token, trace), http.StatusForbidden)
	status(t, call(t, f.app.handler, http.MethodGet, wanted+"&limit=3", "", token, trace), http.StatusBadRequest)
	status(t, call(t, f.app.handler, http.MethodPost, wanted, "{}", rootToken, trace), http.StatusMethodNotAllowed)
	mu.Lock()
	deniedQueries := len(queries)
	mu.Unlock()
	if deniedQueries != 0 || len(sink.spans) != 0 {
		t.Fatal("denied cases reached the query or the worker")
	}

	wantStatus := http.StatusOK
	if builtinK8sMonitorEditionDisabled && !tc.hasProjection {
		wantStatus = http.StatusNotImplemented
	}
	get := call(t, f.app.handler, http.MethodGet, wanted, "", token, trace)
	status(t, get, wantStatus)
	if wantStatus == http.StatusOK {
		if get.Body.String() != expectedMonitorEventBody {
			t.Fatalf("saved event DTO changed: %s", get.Body.String())
		}
	} else if jsonBody(t, get)["code"] != "feature_disabled" {
		t.Fatal(get.Body.String())
	}
	head := call(t, f.app.handler, http.MethodHead, wanted, "", token, trace)
	status(t, head, wantStatus)
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") != get.Header().Get("Content-Length") {
		t.Fatal("HEAD metadata does not match GET", head.Header(), get.Header())
	}
	wantQueries := 2
	if wantStatus == http.StatusNotImplemented && tc.workerSpan == "" {
		wantQueries = 0
	}
	mu.Lock()
	defer mu.Unlock()
	if len(queries) != wantQueries {
		t.Fatalf("query count = %d, want %d (no replay)", len(queries), wantQueries)
	}
	for _, sql := range queries {
		for _, expected := range []string{
			"cluster_id = '" + cluster.ID + "'", "ts >= now() - INTERVAL 86400 SECOND", "AND kind = 'k8s_event'",
			"AND workload = 'fixture-app'", "AND namespace IN ('fixture')", "ORDER BY ts DESC LIMIT 2\nFORMAT JSONEachRow",
		} {
			if !strings.Contains(sql, expected) {
				t.Fatalf("query did not preserve host-owned scope or limits (%q): %s", expected, sql)
			}
		}
	}
	wantSpans := 0
	if tc.workerSpan != "" {
		wantSpans = 2
	}
	seen := 0
	for _, span := range sink.spans {
		if span.Name == k8sMonitorEventSpan {
			seen++
			if span.Status != tc.workerSpan || span.TraceID != parent.TraceID || len(span.Attributes) != 0 {
				t.Fatalf("wrong monitor worker attribution: %+v", span)
			}
		}
	}
	if seen != wantSpans {
		t.Fatalf("monitor worker spans = %d, want %d", seen, wantSpans)
	}
}

func TestIntegratedK8sMonitorEventsExactInstalledWorker(t *testing.T) {
	active, sha := os.Getenv("OTTO_K8S_MONITOR_TEST_ACTIVE"), os.Getenv("OTTO_K8S_MONITOR_TEST_SHA256")
	if active == "" || sha == "" {
		t.Skip("set both installed Kubernetes monitor candidate pins")
	}
	selected, ok := spa.NewFirstPartyPluginUI(active).ResolveActive("kubernetes")
	if !ok || selected.Worker.SHA256 != sha {
		t.Fatal("monitor candidate package pin did not verify")
	}
	t.Run("candidate", func(t *testing.T) {
		mountedK8sMonitorEvents(t, monitorEventsMountCase{root: active, workerSpan: "ok", hasProjection: true, enabled: true})
	})
	legacy := os.Getenv("OTTO_K8S_TEST_LEGACY_ACTIVE")
	if legacy != "" {
		t.Run("pinned older package", func(t *testing.T) {
			const oldSHA = "80cd64a4b9d09f478029c75a61a4b4c2eb880904e60923e04e0f4be7a813abea"
			old, ok := spa.NewFirstPartyPluginUI(legacy).ResolveActive("kubernetes")
			if !ok || old.Worker.SHA256 != oldSHA || sha == oldSHA {
				t.Fatal("older installed package pin did not verify")
			}
			mountedK8sMonitorEvents(t, monitorEventsMountCase{root: legacy, workerSpan: "error", enabled: true})
		})
	}
}
