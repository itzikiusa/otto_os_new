package monitor

import (
	"context"
	"errors"
	"otto/internal/core"
	"otto/internal/k8s"
	"strings"
	"testing"
	"time"
)

func TestSourceMonitorNamespaceEventWatchRelistAndFallback(t *testing.T) {
	now := classifyNow(t)
	rv := "40"
	calls := []string{}
	k := &k8s.Kubectl{Program: "fixture", Executor: scrapeExec(func(context.Context, k8s.Invocation) (k8s.CLIOutput, error) {
		t.Fatal("unexpected CLI fallback")
		return k8s.CLIOutput{}, nil
	})}
	gw := scrapeGateway(func(ctx context.Context, m, path string, h [][2]string, b []byte, d time.Duration, cap int) (k8s.RawResponse, error) {
		calls = append(calls, path)
		if strings.Contains(path, "watch=1") {
			if d != 6*time.Second || cap != 32*1024*1024 {
				t.Fatal(d, cap)
			}
			return k8s.RawResponse{Status: 200, Body: []byte(`{"type":"ERROR","object":{"code":410}}`)}, nil
		}
		if d != 30*time.Second || cap != 256*1024*1024 {
			t.Fatal(d, cap)
		}
		return k8s.RawResponse{Status: 200, Body: []byte(`{"metadata":{"resourceVersion":"45"},"items":[{"reason":"BackOff","lastTimestamp":"2030-01-02T12:00:00Z","metadata":{"namespace":"ns"}}]}`)}, nil
	})
	out, e := NamespaceEventHints(context.Background(), k, gw, "ns", &rv, &now)
	if e != nil || len(out.Hints) != 1 || out.ResourceVersion == nil || *out.ResourceVersion != "45" || len(calls) != 2 || calls[0] != "/api/v1/namespaces/ns/events?watch=1&resourceVersion=40&timeoutSeconds=1&allowWatchBookmarks=false" {
		t.Fatal(out, e, calls)
	}
	calls = nil
	gw = scrapeGateway(func(ctx context.Context, m, path string, h [][2]string, b []byte, d time.Duration, cap int) (k8s.RawResponse, error) {
		calls = append(calls, path)
		return k8s.RawResponse{Status: 200, Body: []byte(`{"type":"ADDED","object":{"reason":"BackOff","lastTimestamp":"2030-01-02T12:00:00Z","metadata":{"resourceVersion":"41"}}}`)}, nil
	})
	out, e = NamespaceEventHints(context.Background(), k, gw, "ns", &rv, nil)
	if e != nil || len(calls) != 1 || out.ResourceVersion == nil || *out.ResourceVersion != "41" {
		t.Fatal(out, e, calls)
	}
	fallback := 0
	k.Executor = scrapeExec(func(ctx context.Context, i k8s.Invocation) (k8s.CLIOutput, error) {
		fallback++
		if strings.Join(i.Args, " ") != "get events -n ns -o json" {
			t.Fatal(i)
		}
		return k8s.CLIOutput{Stdout: `{"metadata":{"resourceVersion":"discarded"},"items":[]}`}, nil
	})
	gw = scrapeGateway(func(context.Context, string, string, [][2]string, []byte, time.Duration, int) (k8s.RawResponse, error) {
		return k8s.RawResponse{Status: 401}, nil
	})
	out, e = NamespaceEventHints(context.Background(), k, gw, "ns", nil, nil)
	if e != nil || fallback != 1 || out.ResourceVersion != nil {
		t.Fatal(out, e, fallback)
	}
	gw = scrapeGateway(func(context.Context, string, string, [][2]string, []byte, time.Duration, int) (k8s.RawResponse, error) {
		return k8s.RawResponse{Status: 200, Body: []byte("invalid")}, nil
	})
	if _, e = NamespaceEventHints(context.Background(), k, gw, "ns", nil, nil); e == nil || fallback != 1 {
		t.Fatal("successful invalid list must not fall back", e, fallback)
	}
}
func TestSourceMonitorNamespaceMetricsGatewayCredentialsAndFallback(t *testing.T) {
	count := 0
	k := &k8s.Kubectl{Program: "fixture", Executor: scrapeExec(func(ctx context.Context, i k8s.Invocation) (k8s.CLIOutput, error) {
		count++
		if strings.Join(i.Args, " ") != "get --raw /apis/metrics.k8s.io/v1beta1/namespaces/ns/pods" {
			t.Fatal(i)
		}
		return k8s.CLIOutput{Stdout: `{"items":[]}`}, nil
	})}
	for _, status := range []int{401, 403} {
		gw := scrapeGateway(func(context.Context, string, string, [][2]string, []byte, time.Duration, int) (k8s.RawResponse, error) {
			return k8s.RawResponse{Status: status}, nil
		})
		_, e := NamespaceMetrics(context.Background(), k, gw, "ns")
		var ce core.Error
		if !errors.As(e, &ce) || status == 401 && ce.Kind != core.Unauthorized || status == 403 && ce.Kind != core.Forbidden || count != 0 {
			t.Fatal(status, e, count)
		}
	}
	gw := scrapeGateway(func(ctx context.Context, m, path string, h [][2]string, b []byte, d time.Duration, cap int) (k8s.RawResponse, error) {
		if path != "/apis/metrics.k8s.io/v1beta1/namespaces/ns/pods" || d != 30*time.Second || cap != 64*1024*1024 {
			t.Fatal(path, d, cap)
		}
		return k8s.RawResponse{Status: 503}, nil
	})
	out, e := NamespaceMetrics(context.Background(), k, gw, "ns")
	if e != nil || len(out) != 0 || count != 1 {
		t.Fatal(out, e, count)
	}
	gw = scrapeGateway(func(context.Context, string, string, [][2]string, []byte, time.Duration, int) (k8s.RawResponse, error) {
		return k8s.RawResponse{Status: 200, Body: []byte(`{"items":[{"metadata":{"name":"p","namespace":"ns"},"containers":[{"name":"c","usage":{"cpu":"100m","memory":"1Mi"}}]}]}`)}, nil
	})
	out, e = NamespaceMetrics(context.Background(), k, gw, "ns")
	if e != nil || len(out) != 1 || out[0].CPUMillicores != 100 || out[0].MemBytes != 1048576 || count != 1 {
		t.Fatal(out, e, count)
	}
}
