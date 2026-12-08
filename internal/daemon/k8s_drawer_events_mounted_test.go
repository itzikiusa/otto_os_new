package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"otto/internal/access"
	"otto/internal/core"
	"otto/internal/k8s"
	"otto/internal/secrets"
)

const drawerFixturePod = `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"fixture-pod","namespace":"fixture-ns","uid":"fixture-pod-uid"},"spec":{"containers":[{"name":"fixture-container","image":"fixture.invalid/fixture"}]}}`
const drawerFixtureNode = `{"apiVersion":"v1","kind":"Node","metadata":{"name":"fixture-node"},"spec":{}}`
const drawerFixtureEventsRefused = "fixture optional events denied"
const drawerMissingUID = "invalid: object uid unavailable; cluster-scoped events need the manifest uid"

type drawerEventsExecutor struct {
	mu         sync.Mutex
	calls      []string
	failEvents bool
}

func (f *drawerEventsExecutor) begin(failEvents bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = nil
	f.failEvents = failEvents
}

func (f *drawerEventsExecutor) snapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *drawerEventsExecutor) Execute(_ context.Context, inv k8s.Invocation) (k8s.CLIOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	unexpected := func() (k8s.CLIOutput, error) {
		f.calls = append(f.calls, "unexpected")
		return k8s.CLIOutput{}, errors.New("unexpected Kubernetes drawer fixture invocation")
	}
	if inv.Program != "kubectl" || len(inv.Env) != 0 || len(inv.Stdin) != 0 {
		return unexpected()
	}
	if slices.Equal(inv.Args, []string{"config", "view", "--minify", "--flatten", "--raw", "-o", "json", "--context", "alpha"}) {
		f.calls = append(f.calls, "config")
		return k8s.CLIOutput{Stdout: `{"users":[]}`}, nil
	}
	base := []string{"--context", "alpha", "--request-timeout", k8s.RequestTimeout}
	if len(inv.Args) < len(base) || !slices.Equal(inv.Args[:len(base)], base) {
		return unexpected()
	}
	args := inv.Args[len(base):]
	switch {
	case slices.Equal(args, []string{"get", "pods", "-o", "json", "--namespace=fixture-ns", "--", "fixture-pod"}):
		f.calls = append(f.calls, "pod")
		return k8s.CLIOutput{Stdout: drawerFixturePod}, nil
	case slices.Equal(args, []string{"describe", "pods", "--namespace=fixture-ns", "--", "fixture-pod"}):
		f.calls = append(f.calls, "describe-pod")
		return k8s.CLIOutput{Stdout: "fixture pod description\n"}, nil
	case slices.Equal(args, []string{"get", "events", "-o", "json", "--namespace=fixture-ns", "--field-selector", "involvedObject.uid=fixture-pod-uid"}):
		f.calls = append(f.calls, "events-pod-uid")
		if f.failEvents {
			return k8s.CLIOutput{}, core.Error{Kind: core.Forbidden, Detail: drawerFixtureEventsRefused}
		}
		return k8s.CLIOutput{Stdout: `{"items":[]}`}, nil
	case slices.Equal(args, []string{"describe", "pods", "--namespace=fixture-ns", "--", "fixture-pod-bad-describe"}):
		f.calls = append(f.calls, "describe-pod-refused")
		return k8s.CLIOutput{}, core.Error{Kind: core.Forbidden, Detail: "fixture optional describe denied"}
	case slices.Equal(args, []string{"get", "pods", "-o", "json", "--namespace=fixture-ns", "--", "fixture-pod-no-uid"}):
		f.calls = append(f.calls, "pod-no-uid")
		return k8s.CLIOutput{Stdout: `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"fixture-pod-no-uid","namespace":"fixture-ns"}}`}, nil
	case slices.Equal(args, []string{"get", "events", "-o", "json", "--namespace=fixture-ns", "--field-selector", "involvedObject.name=fixture-pod-no-uid"}):
		f.calls = append(f.calls, "events-pod-name")
		return k8s.CLIOutput{Stdout: `{"items":[]}`}, nil
	case slices.Equal(args, []string{"get", "nodes", "-o", "json", "--", "fixture-node-empty-uid"}):
		f.calls = append(f.calls, "node-empty-uid")
		return k8s.CLIOutput{Stdout: `{"apiVersion":"v1","kind":"Node","metadata":{"name":"fixture-node-empty-uid","uid":""}}`}, nil
	case slices.Equal(args, []string{"get", "nodes", "-o", "json", "--", "fixture-node-invalid-uid"}):
		f.calls = append(f.calls, "node-invalid-uid")
		return k8s.CLIOutput{Stdout: `{"apiVersion":"v1","kind":"Node","metadata":{"name":"fixture-node-invalid-uid","uid":"é"}}`}, nil
	case slices.Equal(args, []string{"get", "nodes", "-o", "json", "--", "fixture-node-long-uid"}):
		f.calls = append(f.calls, "node-long-uid")
		return k8s.CLIOutput{Stdout: `{"apiVersion":"v1","kind":"Node","metadata":{"name":"fixture-node-long-uid","uid":"` + strings.Repeat("a", 129) + `"}}`}, nil
	case slices.Equal(args, []string{"get", "nodes", "-o", "json", "--", "fixture-node-short-uid"}):
		f.calls = append(f.calls, "node-short-uid")
		return k8s.CLIOutput{Stdout: `{"apiVersion":"v1","kind":"Node","metadata":{"name":"fixture-node-short-uid","uid":"a"}}`}, nil
	case slices.Equal(args, []string{"get", "events", "-o", "json", "--field-selector", "involvedObject.uid=a"}):
		f.calls = append(f.calls, "events-node-uid")
		return k8s.CLIOutput{Stdout: `{"items":[]}`}, nil
	case slices.Equal(args, []string{"get", "nodes", "-o", "json", "--", "fixture-node"}):
		f.calls = append(f.calls, "node")
		return k8s.CLIOutput{Stdout: drawerFixtureNode}, nil
	case slices.Equal(args, []string{"describe", "nodes", "--", "fixture-node"}):
		f.calls = append(f.calls, "describe-node")
		return k8s.CLIOutput{Stdout: "fixture node description\n"}, nil
	case slices.Equal(args, []string{"get", "events", "-o", "json", "--field-selector", "involvedObject.name=fixture-node"}):
		f.calls = append(f.calls, "events-node-name")
		return k8s.CLIOutput{}, errors.New("fixture node has no UID for Events")
	default:
		return unexpected()
	}
}

func TestIntegratedKubernetesDrawerEventsOutcome(t *testing.T) {
	ctx := context.Background()
	executor := &drawerEventsExecutor{}
	store, err := featureFixtureStore(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var app *application
	t.Cleanup(func() {
		if app != nil && !app.closeWithIngress(app.closeServices) {
			t.Error("Kubernetes drawer fixture application join was unproved")
			return
		}
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	options := privateFixtureBootOptions(t)
	options.Secrets = secrets.NewFileStore(t.TempDir())
	options.Kubernetes.Executor = executor
	options.apiOrigin = "http://127.0.0.1:1" // Mounted recorders only.
	app, err = newApplication(ctx, store, options)
	if err != nil {
		t.Fatal(err)
	}
	app.kubernetes.gateways.Close()
	f := &bootFixture{app: app, store: store, options: options}

	owner, ownerToken := seedAccount(t, f, "drawer-events-owner", true)
	viewer, viewerToken := seedAccount(t, f, "drawer-events-viewer", false)
	outsider, outsiderToken := seedAccount(t, f, "drawer-events-outsider", false)
	for _, userID := range []string{viewer.ID, outsider.ID} {
		if err := access.NewGrantsRepo(store).SetGrants(ctx, userID, []access.Grant{{Feature: access.Kubernetes, Capability: access.View}}); err != nil {
			t.Fatal(err)
		}
	}
	const clusters = "/api/v1/k8s/clusters"
	handler := app.handler
	created := call(t, handler, http.MethodPost, clusters, `{"name":"Drawer Events fixture","context_name":"alpha","default_namespace":"fixture-ns"}`, ownerToken, nil)
	status(t, created, http.StatusCreated)
	var cluster k8s.Cluster
	if err := json.Unmarshal(created.Body.Bytes(), &cluster); err != nil || cluster.ID == "" || cluster.ContextName != "alpha" || cluster.KubeconfigPath != nil {
		t.Fatalf("unexpected synthetic cluster: %v", err)
	}
	policies := access.NewResourceAccessRepo(store)
	policy, err := policies.GetLivePolicy(ctx, access.K8sCluster, cluster.ID)
	if err != nil {
		t.Fatal(err)
	}
	nsScope := []string{"namespace:fixture-ns"}
	policy.Mode = access.Enforced
	policy.Rules = append(policy.Rules,
		access.AccessRule{ID: core.NewID(), SubjectKind: access.SubjectUser, SubjectID: viewer.ID, Effect: access.Allow, Operations: []string{"discover", "resources_view"}},
		access.AccessRule{ID: core.NewID(), SubjectKind: access.SubjectUser, SubjectID: viewer.ID, Effect: access.Allow, Operations: []string{"workloads_view"}, Children: &nsScope},
	)
	if _, err := policies.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: owner.ID}); err != nil {
		t.Fatal(err)
	}
	if got := executor.snapshot(); len(got) != 0 {
		t.Fatalf("setup unexpectedly reached fake executor: %v", got)
	}

	path := clusters + "/" + cluster.ID + "/resource"
	const podQuery = "?kind=pods&name=fixture-pod&ns=fixture-ns"
	podPath := path + podQuery
	t.Run("admission", func(t *testing.T) {
		for _, tc := range []struct {
			path, token, code string
			status            int
		}{
			{podPath, outsiderToken, "not_found", http.StatusNotFound},
			{path + "?kind=pods&name=fixture-pod&ns=other-fixture", viewerToken, "forbidden", http.StatusForbidden},
		} {
			w := call(t, handler, http.MethodGet, tc.path, "", tc.token, nil)
			status(t, w, tc.status)
			body := jsonBody(t, w)
			if body["code"] != tc.code || body["manifest"] != nil || len(executor.snapshot()) != 0 {
				t.Fatal("admission refusal exposed a manifest or reached the executor")
			}
		}
	})

	assertDetail := func(t *testing.T, requestPath, manifest, description string) map[string]any {
		t.Helper()
		w := call(t, handler, http.MethodGet, requestPath, "", viewerToken, nil)
		status(t, w, http.StatusOK)
		body := jsonBody(t, w)
		var wantManifest any
		if err := json.Unmarshal([]byte(manifest), &wantManifest); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(body["manifest"], wantManifest) || body["describe"] != description {
			t.Fatalf("admitted manifest or describe changed: %s", w.Body.String())
		}
		if events, ok := body["events"].([]any); !ok || len(events) != 0 {
			t.Fatalf("expected the empty Events array: %s", w.Body.String())
		}
		return body
	}
	assertCalls := func(t *testing.T, want ...string) {
		t.Helper()
		got := executor.snapshot()
		// The empty credential shape may already be cached for this saved ID.
		if len(got) != 0 && got[0] == "config" {
			got = got[1:]
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("unexpected drawer executor calls: %v, want %v", got, want)
		}
	}

	t.Run("empty_events", func(t *testing.T) {
		executor.begin(false)
		body := assertDetail(t, podPath, drawerFixturePod, "fixture pod description\n")
		assertCalls(t, "pod", "describe-pod", "events-pod-uid")
		if _, present := body["events_error"]; present {
			t.Fatalf("successful empty Events unexpectedly carries events_error: %v", body["events_error"])
		}
	})
	t.Run("optional_failure", func(t *testing.T) {
		executor.begin(true)
		body := assertDetail(t, podPath, drawerFixturePod, "fixture pod description\n")
		assertCalls(t, "pod", "describe-pod", "events-pod-uid")
		if got, want := body["events_error"], "forbidden: "+drawerFixtureEventsRefused; got != want {
			t.Fatalf("admitted resource omitted its Events failure: got %v, want %q", got, want)
		}
	})
	t.Run("cluster_scope_without_uid", func(t *testing.T) {
		executor.begin(false)
		body := assertDetail(t, path+"?kind=nodes&name=fixture-node", drawerFixtureNode, "fixture node description\n")
		assertCalls(t, "node", "describe-node")
		const want = "invalid: object uid unavailable; cluster-scoped events need the manifest uid"
		if got := body["events_error"]; got != want {
			t.Fatalf("missing cluster-scope UID refusal: got %v, want %q", got, want)
		}
	})

	t.Run("selected_sections", func(t *testing.T) {
		for _, tc := range []struct {
			name, query, manifest, describe string
			sections                        []any
			calls                           []string
			eventsRefusal                   bool
			eventError, describeError       string
		}{
			{name: "manifest", query: podQuery + "&sections=manifest", manifest: drawerFixturePod,
				sections: []any{"manifest"}, calls: []string{"pod"}},
			{name: "describe", query: podQuery + "&sections=describe", describe: "fixture pod description\n",
				sections: []any{"describe"}, calls: []string{"describe-pod"}},
			{name: "describe_refusal", query: "?kind=pods&name=fixture-pod-bad-describe&ns=fixture-ns&sections=describe",
				describe: "(describe failed: forbidden: fixture optional describe denied)", describeError: "forbidden: fixture optional describe denied",
				sections: []any{"describe"}, calls: []string{"describe-pod-refused"}},
			{name: "events_bound_to_manifest", query: podQuery + "&sections=events&uid=" + strings.Repeat("H", 128),
				sections: []any{"events"}, calls: []string{"pod", "events-pod-uid"}},
			{name: "events_refusal", query: podQuery + "&sections=events&uid=%20%20", eventsRefusal: true,
				eventError: "forbidden: " + drawerFixtureEventsRefused, sections: []any{"events"}, calls: []string{"pod", "events-pod-uid"}},
			{name: "manifest_and_events", query: podQuery + "&sections=events,%20manifest,%20events", manifest: drawerFixturePod, eventsRefusal: true,
				eventError: "forbidden: " + drawerFixtureEventsRefused, sections: []any{"manifest", "events"}, calls: []string{"pod", "events-pod-uid"}},
			{name: "default_blank_list", query: podQuery + "&sections=%20,%20", manifest: drawerFixturePod, describe: "fixture pod description\n",
				sections: []any{"manifest", "describe", "events"}, calls: []string{"pod", "describe-pod", "events-pod-uid"}},
			{name: "namespaced_fallback", query: "?kind=pods&name=fixture-pod-no-uid&ns=fixture-ns&sections=events&uid=fixture-pod-uid",
				sections: []any{"events"}, calls: []string{"pod-no-uid", "events-pod-name"}},
			{name: "cluster_empty_uid", query: "?kind=nodes&name=fixture-node-empty-uid&sections=events",
				sections: []any{"events"}, calls: []string{"node-empty-uid"}, eventError: drawerMissingUID},
			{name: "cluster_invalid_uid", query: "?kind=nodes&name=fixture-node-invalid-uid&sections=events",
				sections: []any{"events"}, calls: []string{"node-invalid-uid"}, eventError: drawerMissingUID},
			{name: "cluster_long_uid", query: "?kind=nodes&name=fixture-node-long-uid&sections=events",
				sections: []any{"events"}, calls: []string{"node-long-uid"}, eventError: drawerMissingUID},
			{name: "cluster_first_byte_uid", query: "?kind=nodes&name=fixture-node-short-uid&sections=events",
				sections: []any{"events"}, calls: []string{"node-short-uid", "events-node-uid"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				executor.begin(tc.eventsRefusal)
				w := call(t, handler, http.MethodGet, path+tc.query, "", viewerToken, nil)
				status(t, w, http.StatusOK)
				assertCalls(t, tc.calls...)
				body := jsonBody(t, w)
				var wantManifest any
				if tc.manifest != "" {
					if err := json.Unmarshal([]byte(tc.manifest), &wantManifest); err != nil {
						t.Fatal(err)
					}
				}
				if manifest, present := body["manifest"]; !present || !reflect.DeepEqual(manifest, wantManifest) {
					t.Fatalf("unexpected manifest projection: %s", w.Body.String())
				}
				if body["describe"] != tc.describe || !reflect.DeepEqual(body["sections"], tc.sections) {
					t.Fatalf("unexpected section projection: %s", w.Body.String())
				}
				if events, ok := body["events"].([]any); !ok || len(events) != 0 {
					t.Fatalf("expected the empty Events array: %s", w.Body.String())
				}
				for key, expected := range map[string]string{"events_error": tc.eventError, "describe_error": tc.describeError} {
					if value, present := body[key]; present != (expected != "") || (present && value != expected) {
						t.Fatalf("unexpected optional section outcome: %s", w.Body.String())
					}
				}
			})
		}
	})

	t.Run("invalid_query_before_executor", func(t *testing.T) {
		executor.begin(false)
		hidden := call(t, handler, http.MethodGet, path+podQuery+"&sections=other", "", outsiderToken, nil)
		status(t, hidden, http.StatusNotFound)
		scoped := call(t, handler, http.MethodGet, path+"?kind=pods&name=fixture-pod&ns=other-fixture&sections=other", "", viewerToken, nil)
		status(t, scoped, http.StatusForbidden)
		if calls := executor.snapshot(); len(calls) != 0 {
			t.Fatalf("unauthorized section validation reached the executor: %v", calls)
		}
		for _, tc := range []struct{ query, message string }{
			{podQuery + "&sections=manifest,other", "unknown resource detail section 'other'"},
			{podQuery + "&sections=events&uid=a%2Cb", "invalid object uid"},
			{podQuery + "&sections=events&uid=%C3%A9", "invalid object uid"},
			{podQuery + "&sections=manifest&uid=" + strings.Repeat("a", 129), "invalid object uid"},
		} {
			executor.begin(false)
			w := call(t, handler, http.MethodGet, path+tc.query, "", viewerToken, nil)
			status(t, w, http.StatusBadRequest)
			if jsonBody(t, w)["message"] != "invalid: "+tc.message || len(executor.snapshot()) != 0 {
				t.Fatal("invalid selection changed the response or reached the executor")
			}
		}
	})
}
