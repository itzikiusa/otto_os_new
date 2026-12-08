package monitor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/core"
	"otto/internal/k8s"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

type scrapeExec func(context.Context, k8s.Invocation) (k8s.CLIOutput, error)

func (f scrapeExec) Execute(ctx context.Context, i k8s.Invocation) (k8s.CLIOutput, error) {
	return f(ctx, i)
}

type scrapeGateway func(context.Context, string, string, [][2]string, []byte, time.Duration, int) (k8s.RawResponse, error)

func (f scrapeGateway) Request(ctx context.Context, m, p string, h [][2]string, b []byte, d time.Duration, cap int) (k8s.RawResponse, error) {
	return f(ctx, m, p, h, b, d, cap)
}
func TestSourceMonitorPickTransportExplicitAutoAndSniffLimit(t *testing.T) {
	calls := 0
	gw := scrapeGateway(func(ctx context.Context, m, p string, h [][2]string, b []byte, d time.Duration, cap int) (k8s.RawResponse, error) {
		calls++
		if m != "GET" || d != 5*time.Second || cap != MaxProbeBody || !strings.HasSuffix(p, "/m") {
			t.Fatal(m, p, d, cap)
		}
		return k8s.RawResponse{Status: 404, Body: []byte(`{"kind":"Status","reason":"NotFound"}`)}, nil
	})
	targets := []ScrapeTarget{{Namespace: "ns", Pod: "a", Port: 80}, {Namespace: "ns", Pod: "b", Port: 80}, {Namespace: "ns", Pod: "c", Port: 80}, {Namespace: "ns", Pod: "d", Port: 80}}
	got, cache := PickTransportMulti(context.Background(), nil, gw, Auto, targets, "/m")
	if got != UsedProxy || cache || calls != 3 {
		t.Fatal(got, cache, calls)
	}
	got, cache = PickTransportMulti(context.Background(), nil, gw, PortForward, targets, "/m")
	if got != UsedPortForward || !cache || calls != 3 {
		t.Fatal(got, cache, calls)
	}
	k := &k8s.Kubectl{Program: "fixture", Executor: scrapeExec(func(ctx context.Context, i k8s.Invocation) (k8s.CLIOutput, error) {
		calls++
		if i.Timeout != 5*time.Second || strings.Join(i.Args, " ") != "get --raw /api/v1/namespaces/ns/pods/a:80/proxy/m" {
			t.Fatal(i)
		}
		return k8s.CLIOutput{Status: 1, Stderr: "Error from server (Forbidden): denied"}, nil
	})}
	got, cache = PickTransportMulti(context.Background(), k, nil, Auto, targets, "/m")
	if got != UsedPortForward || !cache || calls != 4 {
		t.Fatal(got, cache, calls)
	}
}
func TestSourceMonitorFetchProxyOrderingCapsAndGatewayStatus(t *testing.T) {
	p := []Probe{{Name: "a", Path: "/a", TimeoutMS: 100}, {Name: "b", Path: "/b", TimeoutMS: 4000}}
	calls := 0
	k := &k8s.Kubectl{Program: "fixture", Executor: scrapeExec(func(ctx context.Context, i k8s.Invocation) (k8s.CLIOutput, error) {
		calls++
		want := 3 * time.Second
		if calls == 2 {
			want = 6 * time.Second
		}
		if i.Timeout != want || i.StdoutCap == nil || *i.StdoutCap != MaxProbeBody {
			t.Fatal(i)
		}
		return k8s.CLIOutput{Stdout: "body"}, nil
	})}
	target := ScrapeTarget{Namespace: "ns", Pod: "a", Port: 80}
	results := FetchVia(context.Background(), k, nil, UsedProxy, target, p, k8s.ForwardOptions{})
	if len(results) != 2 || results[0].Err != nil || results[0].Result.Probe != "a" || results[1].Result.Status != 200 {
		t.Fatal(results)
	}
	gw := scrapeGateway(func(context.Context, string, string, [][2]string, []byte, time.Duration, int) (k8s.RawResponse, error) {
		return k8s.RawResponse{Status: 503, Body: []byte("app unavailable")}, nil
	})
	results = FetchVia(context.Background(), k, gw, UsedProxy, target, p, k8s.ForwardOptions{})
	for _, r := range results {
		var e core.Error
		if !errors.As(r.Err, &e) || e.Kind != core.Upstream || e.Detail != "HTTP 503" {
			t.Fatal(r)
		}
	}
}
func TestPrivateMonitorForwardProcess(t *testing.T) {
	if os.Getenv("OTTO_MONITOR_FORWARD_FIXTURE") != "1" {
		return
	}
	if gate := os.Getenv("OTTO_MONITOR_FORWARD_READY_GATE"); gate != "" {
		if e := os.WriteFile(filepath.Join(gate, strconv.Itoa(os.Getpid())), []byte("owned fixture"), 0600); e != nil {
			os.Exit(90)
		}
		for {
			if _, e := os.Stat(filepath.Join(gate, "ready")); e == nil {
				break
			}
			time.Sleep(time.Millisecond)
		}
	}
	fmt.Printf("Forwarding from 127.0.0.1:%s -> 9000\n", os.Getenv("OTTO_MONITOR_FORWARD_PORT"))
	select {}
}
func monitorForwardFixture(t *testing.T, port int) (*k8s.Kubectl, k8s.ForwardOptions) {
	t.Helper()
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	k := &k8s.Kubectl{Program: exe, BaseStream: []string{"-test.run=^TestPrivateMonitorForwardProcess$", "--"}}
	return k, k8s.ForwardOptions{Environment: []string{"OTTO_MONITOR_FORWARD_FIXTURE=1", "OTTO_MONITOR_FORWARD_PORT=" + strconv.Itoa(port)}}
}
func TestSourceMonitorForwardProbeReadCapStatusAndRedirect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != "" || r.Header.Get("Accept") != "*/*" {
			t.Errorf("headers %v", r.Header)
		}
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/status", http.StatusFound)
		case "/status":
			w.WriteHeader(503)
			io.WriteString(w, "app")
		case "/cap":
			w.Write(bytes.Repeat([]byte{255}, 9*1024*1024))
		default:
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	port, _ := strconv.Atoi(strings.Split(strings.TrimPrefix(server.URL, "http://"), ":")[1])
	k, o := monitorForwardFixture(t, port)
	probes := []Probe{{Name: "redirect", Path: "/redirect", TimeoutMS: 3000}, {Name: "cap", Path: "/cap", TimeoutMS: 3000}}
	results := FetchVia(context.Background(), k, nil, UsedPortForward, ScrapeTarget{Namespace: "shop", Pod: "api", Port: 9000}, probes, o)
	if len(results) != 2 || results[0].Err != nil || results[0].Result.Status != 503 || results[0].Result.Body != "app" {
		t.Fatal(results)
	}
	if results[1].Err != nil || len(results[1].Result.Body) > MaxProbeBody || !utf8.ValidString(results[1].Result.Body) || results[1].Result.Body == "" {
		t.Fatal("body cap", results[1].Err, len(results[1].Result.Body))
	}
}
func TestSourceMonitorCappedBodyLossyAndSpawnErrorPerProbe(t *testing.T) {
	body, e := ReadProbeBody(bytes.NewReader([]byte{0xe2, 0x82}), 10)
	if e != nil || body != "�" {
		t.Fatal(body, e)
	}
	body, e = ReadProbeBody(bytes.NewReader([]byte{255, 255, 255}), 5)
	if e != nil || body != "�" {
		t.Fatal(body, e)
	}
	out := FetchVia(context.Background(), &k8s.Kubectl{Program: "/private/no-such-kubectl"}, nil, UsedPortForward, ScrapeTarget{}, []Probe{{Name: "a"}, {Name: "b"}}, k8s.ForwardOptions{Environment: []string{}})
	if len(out) != 2 {
		t.Fatal(len(out))
	}
	for _, r := range out {
		var e core.Error
		if !errors.As(r.Err, &e) || e.Kind != core.Upstream || !strings.HasPrefix(e.Detail, "upstream: spawn kubectl port-forward:") {
			t.Fatal(r.Err)
		}
	}
}
