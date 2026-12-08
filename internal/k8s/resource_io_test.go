package k8s

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/core"
)

type gatewayFunc func(context.Context, string, string, [][2]string, []byte, time.Duration, int) (RawResponse, error)

func (f gatewayFunc) Request(c context.Context, m, p string, h [][2]string, b []byte, d time.Duration, n int) (RawResponse, error) {
	return f(c, m, p, h, b, d, n)
}
func TestResourceListGatewayPagingMetricsAndKubectlFallback(t *testing.T) {
	ctx := context.Background()
	k := NewKubectl("private-kubectl", Cluster{ContextName: "fixture"}, nil)
	var calls []Invocation
	k.Executor = executorFunc(func(_ context.Context, inv Invocation) (CLIOutput, error) {
		calls = append(calls, inv)
		data, _ := json.Marshal(fixtureJSON(t, "pods"))
		return CLIOutput{Stdout: string(data)}, nil
	})
	var paths []string
	gateway := gatewayFunc(func(_ context.Context, method, path string, headers [][2]string, _ []byte, timeout time.Duration, cap int) (RawResponse, error) {
		paths = append(paths, path)
		if method != "GET" || timeout != 30*time.Second || cap != 64<<20 {
			t.Fatal(method, timeout, cap)
		}
		if strings.Contains(path, "metrics.k8s.io") {
			b, _ := json.Marshal(fixtureJSON(t, "pod_metrics"))
			return RawResponse{Status: 200, Body: b}, nil
		}
		if strings.Contains(path, "continue=") {
			return RawResponse{Status: 200, Body: []byte(`{"items":[],"metadata":{}}`)}, nil
		}
		b, _ := json.Marshal(map[string]any{"items": []any{arrAt(fixtureJSON(t, "pods"), "/items")[0]}, "metadata": map[string]any{"continue": "next token"}})
		return RawResponse{Status: 200, Body: b}, nil
	})
	rows, hasMetrics, e := ListResources(ctx, k, gateway, Pods, ptr("shop"), ptr("app=web"), nil, true)
	if e != nil || len(rows) != 1 || !hasMetrics || len(calls) != 0 || len(paths) != 3 || !strings.Contains(paths[0], "labelSelector=app%3Dweb") || !strings.Contains(paths[1], "continue=next%20token") {
		t.Fatal(rows, hasMetrics, e, calls, paths)
	}
	eqPointer(t, rows[0].CPU, int64(252))
	failed := gatewayFunc(func(context.Context, string, string, [][2]string, []byte, time.Duration, int) (RawResponse, error) {
		return RawResponse{Status: 403}, nil
	})
	rows, _, e = ListResources(ctx, k, failed, Pods, nil, nil, ptr("crashloop"), false)
	if e != nil || len(rows) != 1 || rows[0].Name != "worker-crash" || !reflect.DeepEqual(calls[0].Args, k.Argv("get", "pods", "-o", "json", "-A")) {
		t.Fatal(rows, e, calls)
	}
	if got := EncodeQuery("tier in (a,b),!x"); got != "tier%20in%20%28a%2Cb%29%2C%21x" {
		t.Fatal(got)
	}
}
func TestResourceMetricsErrorsAndDetailSecretRedaction(t *testing.T) {
	ctx := context.Background()
	k := NewKubectl("private-kubectl", Cluster{ContextName: "fixture"}, nil)
	k.Executor = executorFunc(func(context.Context, Invocation) (CLIOutput, error) {
		return CLIOutput{}, core.Error{Kind: core.Upstream, Detail: "private offline"}
	})
	if rows, available, e := Metrics(ctx, k, nil, nil); e != nil || available || len(rows) != 0 {
		t.Fatal(rows, available, e)
	}
	_, _, e := Metrics(ctx, k, nil, ptr("pod"))
	errorKind(t, e, core.Invalid)
	k.Executor = executorFunc(func(context.Context, Invocation) (CLIOutput, error) {
		return CLIOutput{}, core.Error{Kind: core.NotFound, Detail: "podmetrics missing"}
	})
	if rows, available, e := Metrics(ctx, k, ptr("shop"), ptr("web")); e != nil || !available || len(rows) != 0 {
		t.Fatal(rows, available, e)
	}
	k.Executor = executorFunc(func(context.Context, Invocation) (CLIOutput, error) {
		return CLIOutput{}, core.Error{Kind: core.Forbidden, Detail: "RBAC"}
	})
	_, _, e = Metrics(ctx, k, nil, nil)
	errorKind(t, e, core.Forbidden)
	var mu sync.Mutex
	var calls []Invocation
	k.Executor = executorFunc(func(_ context.Context, inv Invocation) (CLIOutput, error) {
		mu.Lock()
		calls = append(calls, inv)
		mu.Unlock()
		argv := strings.Join(inv.Args, " ")
		if strings.Contains(argv, "describe") {
			return CLIOutput{Stdout: "Name: secret\nData\n====\n  password: raw-secret\nEvents:\n  none\n"}, nil
		}
		if strings.Contains(argv, " events ") {
			return CLIOutput{Stdout: `{"items":[]}`}, nil
		}
		return CLIOutput{Stdout: `{"kind":"Secret","metadata":{"uid":"fixture-uid","managedFields":[],"annotations":{"kubectl.kubernetes.io/last-applied-configuration":"raw-secret"}},"data":{"password":"raw-secret"}}`}, nil
	})
	detail, e := ResourceDetail(ctx, k, Secrets, ptr("shop"), "test")
	if e != nil {
		t.Fatal(e)
	}
	raw, _ := json.Marshal(detail)
	if strings.Contains(string(raw), "raw-secret") || strings.Contains(string(raw), "managedFields") || strAt(detail["manifest"], "/data/password") != "<redacted>" {
		t.Fatal(string(raw))
	}
	if len(calls) != 3 {
		t.Fatal(calls)
	}
	k.Executor = executorFunc(func(context.Context, Invocation) (CLIOutput, error) { return CLIOutput{}, errors.New("synthetic") })
	if _, e = ResourceDetail(ctx, k, Pods, nil, "--context=other"); e == nil || !strings.Contains(e.Error(), "invalid Kubernetes object name") {
		t.Fatal(e)
	}
}

func TestEmptyGatewayJSONFallsBackRatherThanReportingAnEmptyCluster(t *testing.T) {
	k := NewKubectl("private-kubectl", Cluster{ContextName: "fixture"}, nil)
	calls := 0
	k.Executor = executorFunc(func(context.Context, Invocation) (CLIOutput, error) {
		calls++
		raw, _ := json.Marshal(fixtureJSON(t, "pods"))
		return CLIOutput{Stdout: string(raw)}, nil
	})
	empty := gatewayFunc(func(context.Context, string, string, [][2]string, []byte, time.Duration, int) (RawResponse, error) {
		return RawResponse{Status: 200, Body: []byte(" \n")}, nil
	})
	rows, _, e := ListResources(context.Background(), k, empty, Pods, nil, nil, nil, false)
	if e != nil || len(rows) != 7 || calls != 1 {
		t.Fatal("source gateway parses strict JSON before fallback", len(rows), calls, e)
	}
}
