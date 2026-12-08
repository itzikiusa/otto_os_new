package k8s

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"otto/internal/core"
	"strings"
	"testing"
	"time"
)

func TestForwardPortSourceParser(t *testing.T) {
	for _, line := range []string{"Forwarding from 127.0.0.1:54321 -> 9000", "Forwarding from [::1]:54321 -> 9000", " Forwarding from arbitrary:+54321 "} {
		p := ParseForwardPort(line)
		if p == nil || *p != 54321 {
			t.Fatal(line, p)
		}
	}
	if p := ParseForwardPort("Forwarding from arbitrary:0"); p == nil || *p != 0 {
		t.Fatal("source accepts u16 zero", p)
	}
	for _, line := range []string{"error: unable to forward", "", "Forwarding from a:65536", "Forwarding from a:1x", "Forwarding from a:-1"} {
		if ParseForwardPort(line) != nil {
			t.Fatal(line)
		}
	}
}
func TestPrivateForwardProcess(t *testing.T) {
	if os.Getenv("OTTO_K8S_FORWARD_FIXTURE") != "1" {
		return
	}
	if os.Getenv("OTTO_PRIVATE_FORWARD_FAIL") == "1" {
		fmt.Fprintln(os.Stderr, "first line\nsecond line")
		os.Exit(1)
	}
	if os.Getenv("OTTO_PRIVATE_FORWARD_BLANK") == "1" {
		fmt.Fprintln(os.Stderr, "\nsecond line")
		os.Exit(1)
	}
	args := strings.Join(os.Args, " ")
	if !strings.Contains(args, "port-forward -n shop pod/api 0:8080 --address 127.0.0.1") || strings.Contains(args, "--request-timeout") {
		fmt.Fprintln(os.Stderr, "wrong source argv")
		os.Exit(92)
	}
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		os.Exit(93)
	}
	fmt.Printf("Forwarding from %s -> 8080\n", listener.Addr())
	http.Serve(listener, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(os.Stdout, "Handling connection")
		fmt.Fprintln(os.Stderr, "fixture stderr drain")
		switch r.URL.Path {
		case "/blocked":
			if err := os.WriteFile(os.Getenv("OTTO_PRIVATE_FORWARD_ENTERED"), []byte("entered"), 0600); err != nil {
				http.Error(w, "fixture marker", 500)
				return
			}
			w.WriteHeader(200)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case "/redirect":
			w.Header().Set("Location", "http://127.0.0.1:1/unreachable")
			w.WriteHeader(302)
		case "/big":
			io.WriteString(w, strings.Repeat("x", PodHTTPMaxBody+10))
		default:
			io.WriteString(w, "private-forward")
		}
	}))
	os.Exit(0)
}
func privateForwardConfig(t *testing.T) (*Kubectl, ForwardOptions) {
	t.Helper()
	program, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	return &Kubectl{Program: program, BaseStream: []string{"-test.run=^TestPrivateForwardProcess$", "--"}}, ForwardOptions{Environment: []string{"OTTO_K8S_FORWARD_FIXTURE=1"}}
}
func TestForwardPrivateLifecycleAndErrorSemantics(t *testing.T) {
	k, o := privateForwardConfig(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f, e := SpawnForward(ctx, k, ForwardTarget{Namespace: "shop", Pod: "api", Port: 8080}, o)
	if e != nil {
		t.Fatal(e)
	}
	client := &http.Client{Timeout: time.Second, Transport: &http.Transport{Proxy: nil}}
	defer client.CloseIdleConnections()
	resp, e := client.Get(fmt.Sprintf("http://127.0.0.1:%d/", f.Port))
	if e != nil {
		f.Close()
		t.Fatal(e)
	}
	body, e := io.ReadAll(resp.Body)
	resp.Body.Close()
	if e != nil || string(body) != "private-forward" {
		f.Close()
		t.Fatal(string(body), e)
	}
	cancel()
	if e = f.Close(); e != nil {
		t.Fatal(e)
	}
	f.Close()
	select {
	case <-f.process.done:
	default:
		t.Fatal("child not reaped")
	}
	select {
	case <-f.stdoutDone:
	default:
		t.Fatal("stdout drainer not joined")
	}
	for _, tc := range []struct{ env, want string }{{"OTTO_PRIVATE_FORWARD_FAIL=1", "first line"}, {"OTTO_PRIVATE_FORWARD_BLANK=1", ""}} {
		k, o := privateForwardConfig(t)
		o.Environment = append(o.Environment, tc.env)
		_, e := SpawnForward(context.Background(), k, ForwardTarget{Namespace: "shop", Pod: "api", Port: 8080}, o)
		errorKind(t, e, core.Upstream)
		if e.Error() != "upstream: port-forward to shop/api exited: "+tc.want {
			t.Fatal(e)
		}
	}
	k = &Kubectl{Program: "/private-fixture-no-such-kubectl"}
	_, e = SpawnForward(context.Background(), k, ForwardTarget{}, ForwardOptions{Environment: []string{}})
	errorKind(t, e, core.Upstream)
	if !strings.Contains(e.Error(), "spawn kubectl port-forward:") {
		t.Fatal(e)
	}
}
