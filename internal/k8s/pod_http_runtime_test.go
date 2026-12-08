package k8s

import (
	"context"
	"fmt"
	"os"
	"otto/internal/core"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

type podGatewayFunc func(context.Context, string, string, [][2]string, []byte, time.Duration, int) (RawResponse, error)

func (f podGatewayFunc) Request(c context.Context, m, p string, h [][2]string, b []byte, d time.Duration, n int) (RawResponse, error) {
	return f(c, m, p, h, b, d, n)
}
func TestPodHTTPOnlySourceSafeProxyFailuresFallBack(t *testing.T) {
	v, e := ValidatePodHTTP(PodHTTPRequest{Namespace: "shop", Pod: optional("api"), Port: 8080, Method: "POST", Path: "/actuator", Body: optional("private-body")})
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		name, method, message string
		raw                   *RawResponse
		wantForward           bool
	}{
		{name: "mutation-delivered", method: "POST", message: "kubectl proxy: EOF"},
		{name: "mutation-read-cut", method: "DELETE", message: "read body: unexpected EOF"},
		{name: "timeout-read", method: "GET", message: "timeout"},
		{name: "timeout-write", method: "POST", message: "timeout"},
		{name: "socket-before-send", method: "POST", message: "kubectl proxy socket: closed", wantForward: true},
		{name: "build-before-send", method: "POST", message: "proxy request: bad", wantForward: true},
		{name: "read-failure", method: "GET", message: "kubectl proxy: EOF", wantForward: true},
		{name: "proxy-rbac", method: "POST", raw: &RawResponse{Status: 403, Body: []byte(`{"kind":"Status","message":"pods/proxy forbidden"}`)}, wantForward: true},
		{name: "application-forbidden", method: "POST", raw: &RawResponse{Status: 403, Body: []byte("app says no")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := v
			v.Method = tc.method
			forwarded := 0
			gw := podGatewayFunc(func(_ context.Context, m, path string, _ [][2]string, b []byte, d time.Duration, cap int) (RawResponse, error) {
				if m != tc.method || path != "/api/v1/namespaces/shop/pods/api:8080/proxy/actuator" || string(b) != "private-body" || d != 10*time.Second || cap != PodHTTPMaxBody {
					t.Fatal(m, path, string(b), d, cap)
				}
				if tc.raw != nil {
					return *tc.raw, nil
				}
				return RawResponse{}, core.Error{Kind: core.Upstream, Detail: tc.message}
			})
			got := onePodHTTP(context.Background(), nil, gw, v, "api", func(context.Context, *Kubectl, ValidatedPodHTTP, string) (RawResponse, error) {
				forwarded++
				return RawResponse{Status: 201, Headers: [][2]string{{"Authorization", "private-fixture"}, {"x-test", "ok"}}, Body: []byte("forward")}, nil
			})
			if (forwarded == 1) != tc.wantForward {
				t.Fatal(got, forwarded)
			}
			if tc.wantForward {
				if got.Via != "port_forward" || got.Status == nil || *got.Status != 201 || got.Error != nil || got.Headers["Authorization"] != "[redacted]" {
					t.Fatal(got)
				}
			} else if tc.raw == nil {
				if got.Error == nil || got.Via != "proxy" || got.Status != nil || got.Headers == nil {
					t.Fatal(got)
				}
			} else if got.Status == nil || *got.Status != 403 || got.Error != nil {
				t.Fatal(got)
			}
		})
	}
}
func TestPodHTTPActualPrivateForwardAndRedirectCap(t *testing.T) {
	k, o := privateForwardConfig(t)
	for _, tc := range []struct {
		path   string
		status int
		body   string
		cut    bool
	}{
		{"/", 200, "private-forward", false},
		{"/redirect", 302, "", false},
		{"/big", 200, strings.Repeat("x", PodHTTPMaxBody), true},
	} {
		v, e := ValidatePodHTTP(PodHTTPRequest{Namespace: "shop", Pod: optional("api"), Port: 8080, Method: "POST", Path: tc.path, Body: optional("private-body")})
		if e != nil {
			t.Fatal(e)
		}
		got, e := forwardPodHTTPRequest(context.Background(), k, v, "api", o)
		if e != nil || got.Status != tc.status || string(got.Body) != tc.body || got.Truncated != tc.cut {
			t.Fatal(got.Status, len(got.Body), got.Truncated, e)
		}
	}
}
func TestPodHTTPActualPrivateProxyWorkloadRunAndForget(t *testing.T) {
	k, o := privateProxyConfig(t)
	k.Executor = executorFunc(func(_ context.Context, inv Invocation) (CLIOutput, error) {
		if strings.Contains(strings.Join(inv.Args, " "), "deployments/api") {
			return CLIOutput{Stdout: `{"spec":{"selector":{"matchLabels":{"app":"api"}}}}`}, nil
		}
		return CLIOutput{Stdout: `{"items":[{"metadata":{"name":"z"},"status":{"phase":"Running"}},{"metadata":{"name":"a"},"status":{"phase":"Running"}}]}`}, nil
	})
	service := NewPodHTTP(o)
	defer service.Close()
	v, e := ValidatePodHTTP(PodHTTPRequest{Namespace: "shop", Workload: &WorkloadRef{Kind: "deployment", Name: "api"}, Port: 8080, Method: "GET", Path: "/health"})
	if e != nil {
		t.Fatal(e)
	}
	got, e := service.Run(context.Background(), k, "cluster", v)
	if e != nil || len(got.Results) != 2 || got.TargetName != "api" || got.Mutating {
		t.Fatal(got, e)
	}
	names := []string{}
	for _, r := range got.Results {
		names = append(names, r.Pod)
		if r.Status == nil || *r.Status != 200 || r.Error != nil || r.Via != "proxy" || r.Body != fmt.Sprintf("GET:/api/v1/namespaces/shop/pods/%s:8080/proxy/health:", r.Pod) {
			t.Fatal(r)
		}
	}
	if !reflect.DeepEqual(names, []string{"a", "z"}) {
		t.Fatal(names)
	}
	if service.pool.Running() != 1 {
		t.Fatal("proxy not retained")
	}
	service.Forget("cluster")
	if service.pool.Running() != 0 {
		t.Fatal("forgotten cluster retained proxy")
	}
}

func TestPodHTTPCloseCancelsAndJoinsActualForwardRequest(t *testing.T) {
	k, forward := privateForwardConfig(t)
	root, err := os.MkdirTemp("/tmp", "ok8s-close-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	marker := filepath.Join(root, "entered")
	environment := append(forward.Environment, "OTTO_PRIVATE_FORWARD_ENTERED="+marker)
	service := NewPodHTTP(ProxyOptions{TempDir: root, Environment: environment})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	v, err := ValidatePodHTTP(PodHTTPRequest{Namespace: "shop", Pod: optional("api"), Port: 8080, Method: "GET", Path: "/blocked"})
	if err != nil {
		t.Fatal(err)
	}
	returned := make(chan struct{})
	go func() { defer close(returned); service.Run(ctx, k, "cluster", v) }()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err = os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			service.Close()
			<-returned
			t.Fatal("private forward did not receive request")
		}
		time.Sleep(time.Millisecond)
	}
	closed := make(chan struct{})
	go func() { service.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		cancel()
		<-closed
		<-returned
		t.Fatal("service close did not cancel active forward")
	}
	select {
	case <-returned:
	case <-time.After(time.Second):
		cancel()
		<-returned
		t.Fatal("service close did not join active run")
	}
	service.Close()
}
