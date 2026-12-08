package k8s

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"otto/internal/core"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestPrivateProxyProcess(t *testing.T) {
	if os.Getenv("OTTO_K8S_PROXY_TEST_PROCESS") != "1" {
		return
	}
	if os.Getenv("OTTO_PRIVATE_PROXY_FAIL") == "1" {
		fmt.Fprintln(os.Stderr, "error: token=AKIAIOSFODNN7EXAMPLE")
		os.Exit(1)
	}
	sock, accept, reject := "", "", ""
	for _, a := range os.Args {
		if strings.HasPrefix(a, "--unix-socket=") {
			sock = strings.TrimPrefix(a, "--unix-socket=")
		}
		if strings.HasPrefix(a, "--accept-paths=") {
			accept = strings.TrimPrefix(a, "--accept-paths=")
		}
		if strings.HasPrefix(a, "--reject-methods=") {
			reject = strings.TrimPrefix(a, "--reject-methods=")
		}
	}
	listener, e := net.Listen("unix", sock)
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(91)
	}
	if os.Getenv("OTTO_PRIVATE_PROXY_SILENT") != "1" {
		fmt.Println("Starting to serve on unix://" + sock)
	}
	e = http.Serve(listener, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "localhost" {
			http.Error(w, "host", 400)
			return
		}
		allowed := false
		for _, s := range strings.Split(accept, ",") {
			if yes, _ := regexp.MatchString(s, r.URL.Path); yes {
				allowed = true
			}
		}
		if !allowed {
			http.Error(w, "path", 403)
			return
		}
		for _, s := range strings.Split(reject, ",") {
			if yes, _ := regexp.MatchString(s, r.Method); yes {
				http.Error(w, "method", 405)
				return
			}
		}
		if strings.Contains(r.URL.Path, "/wire/") {
			fmt.Fprint(w, r.RequestURI)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/slow") {
			time.Sleep(time.Second)
		}
		if strings.HasSuffix(r.URL.Path, "/drop") {
			_, _ = io.Copy(io.Discard, r.Body)
			f, e := os.OpenFile(os.Getenv("OTTO_PRIVATE_PROXY_DELIVERIES"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
			if e != nil {
				http.Error(w, "fixture marker", 500)
				return
			}
			_, _ = f.WriteString("x")
			_ = f.Close()
			if h, ok := w.(http.Hijacker); ok {
				conn, _, e := h.Hijack()
				if e == nil {
					_ = conn.Close()
				}
			}
			return
		}
		w.Header().Add("X-Fixture", "one")
		w.Header().Add("X-Fixture", "two")
		if strings.HasSuffix(r.URL.Path, "/big") {
			fmt.Fprint(w, strings.Repeat("x", 10000))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/down") {
			w.WriteHeader(503)
			fmt.Fprint(w, "no")
			return
		}
		fmt.Fprintf(w, "%s:%s:%s", r.Method, r.URL.RequestURI(), r.Header.Get("X-Test"))
	}))
	if e != nil {
		os.Exit(92)
	}
	os.Exit(0)
}
func privateProxyConfig(t *testing.T) (*Kubectl, ProxyOptions) {
	t.Helper()
	program, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	root, e := os.MkdirTemp("/tmp", "ok8s-fixture-")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	kc := filepath.Join(root, "config")
	if e = os.WriteFile(kc, []byte("private fixture"), 0600); e != nil {
		t.Fatal(e)
	}
	k := NewKubectl(program, Cluster{KubeconfigPath: &kc, ContextName: "private-test"}, nil)
	k.BaseStream = append([]string{"-test.run=^TestPrivateProxyProcess$", "--"}, k.BaseStream...)
	return k, ProxyOptions{TempDir: root, Environment: []string{"OTTO_K8S_PROXY_TEST_PROCESS=1", "HOME=" + root}}
}
func TestProxyFingerprintKubeconfigSelectionAndPrivateDirectory(t *testing.T) {
	k, o := privateProxyConfig(t)
	lookup := func(name string) (string, bool) {
		if name == "KUBECONFIG" {
			return "/private/a:/private/b", true
		}
		return "", false
	}
	files := KubeconfigFiles(k, lookup, ptr("/private/home"))
	if len(files) != 1 || files[0] != filepath.Join(o.TempDir, "config") {
		t.Fatal(files, k.BaseStream)
	}
	old := proxyFingerprint(k, lookup, nil)
	if e := os.Chtimes(files[0], time.Now().Add(time.Hour), time.Now().Add(time.Hour)); e != nil {
		t.Fatal(e)
	}
	if old == proxyFingerprint(k, lookup, nil) {
		t.Fatal("mtime ignored")
	}
	noPath := &Kubectl{}
	if got := KubeconfigFiles(noPath, lookup, nil); strings.Join(got, ":") != "/private/a:/private/b" {
		t.Fatal(got)
	}
	noPath.Env = [][2]string{{"KUBECONFIG", " "}}
	if got := KubeconfigFiles(noPath, lookup, ptr("/private/home")); len(got) != 1 || got[0] != "/private/home/.kube/config" {
		t.Fatal(got)
	}
	gw, e := StartProxy(context.Background(), k, ProxyMonitor, o)
	if e != nil {
		t.Fatal(e)
	}
	defer gw.Close()
	info, e := os.Stat(gw.dir)
	if e != nil || info.Mode().Perm() != 0700 || len(filepath.Join(gw.dir, "s")) >= 104 {
		t.Fatal(info, e, gw.dir)
	}
	if !gw.UsableFor(k) {
		t.Fatal("fresh proxy not usable")
	}
	changed := *k
	changed.Env = [][2]string{{"X", "new"}}
	if gw.UsableFor(&changed) {
		t.Fatal("env change ignored")
	}
	dir := gw.dir
	gw.Close()
	if _, e = os.Stat(dir); !os.IsNotExist(e) {
		t.Fatal("owned socket directory survived", e)
	}
	if gw.UsableFor(k) {
		t.Fatal("closed proxy usable")
	}
}
func TestProxyPrivateWireCapsFiltersMethodsAndTimeout(t *testing.T) {
	k, o := privateProxyConfig(t)
	gw, e := StartProxy(context.Background(), k, ProxyMonitor, o)
	if e != nil {
		t.Fatal(e)
	}
	defer gw.Close()
	path := "/api/v1/namespaces/ns/pods/p1:9000/proxy/metrics"
	for i := 0; i < 5; i++ {
		r, e := gw.Request(context.Background(), "GET", path, [][2]string{{"Host", "evil"}, {"X-Test", "yes"}}, nil, time.Second, 1000)
		if e != nil || r.Status != 200 || string(r.Body) != "GET:"+path+":yes" || r.Truncated {
			t.Fatal(r, e)
		}
	}
	r, e := gw.Request(context.Background(), "GET", strings.TrimSuffix(path, "metrics")+"big", nil, nil, time.Second, 100)
	if e != nil || len(r.Body) != 100 || !r.Truncated {
		t.Fatal(r, e)
	}
	r, e = gw.Request(context.Background(), "GET", strings.TrimSuffix(path, "metrics")+"down", nil, nil, time.Second, 100)
	if e != nil || r.Status != 503 || string(r.Body) != "no" {
		t.Fatal(r, e)
	}
	r, e = gw.Request(context.Background(), "GET", "/api/v1/namespaces/ns/secrets", nil, nil, time.Second, 100)
	if e != nil || r.Status != 403 {
		t.Fatal(r, e)
	}
	r, e = gw.Request(context.Background(), "POST", path, nil, []byte("x"), time.Second, 100)
	if e != nil || r.Status != 405 {
		t.Fatal(r, e)
	}
	_, e = gw.Request(context.Background(), "GET", strings.TrimSuffix(path, "metrics")+"slow", nil, nil, 30*time.Millisecond, 100)
	errorKind(t, e, core.Upstream)
	if e.Error() != "upstream: timeout" {
		t.Fatal(e)
	}
	_, e = gw.Request(context.Background(), "GET", path, [][2]string{{"Bad\nHeader", "x"}}, nil, time.Second, 100)
	errorKind(t, e, core.Invalid)
	mut, e := StartProxy(context.Background(), k, ProxyMutating, o)
	if e != nil {
		t.Fatal(e)
	}
	defer mut.Close()
	r, e = mut.Request(context.Background(), "DELETE", path, nil, nil, time.Second, 100)
	if e != nil || r.Status != 200 {
		t.Fatal(r, e)
	}
	lists, e := StartProxy(context.Background(), k, ProxyLists, o)
	if e != nil {
		t.Fatal(e)
	}
	defer lists.Close()
	r, e = lists.Request(context.Background(), "GET", "/apis/apps/v1/namespaces/ns/deployments?limit=500", nil, nil, time.Second, 1000)
	if e != nil || r.Status != 200 {
		t.Fatal(r, e)
	}
	r, e = lists.Request(context.Background(), "GET", path, nil, nil, time.Second, 100)
	if e != nil || r.Status != 403 {
		t.Fatal(r, e)
	}
}
func TestProxyStartFailureIsRedactedAndCleansOwnedDirectory(t *testing.T) {
	k, o := privateProxyConfig(t)
	o.Environment = append(o.Environment, "OTTO_PRIVATE_PROXY_FAIL=1")
	_, e := StartProxy(context.Background(), k, ProxyMonitor, o)
	errorKind(t, e, core.Upstream)
	if strings.Contains(e.Error(), "AKIAIOSFODNN7EXAMPLE") || !strings.Contains(e.Error(), "kubectl proxy exited:") {
		t.Fatal(e)
	}
	entries, e := os.ReadDir(o.TempDir)
	if e != nil || len(entries) != 1 {
		t.Fatal(entries, e)
	}
}

func TestProxyNeverReplaysDeliveredMutationWithIdempotencyHeader(t *testing.T) {
	for _, tc := range []struct {
		name, method string
		body         []byte
	}{
		{"nonempty-post", "POST", []byte("private-body")},
		{"empty-post", "POST", nil},
		{"empty-get", "GET", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k, o := privateProxyConfig(t)
			marker := filepath.Join(o.TempDir, "deliveries")
			o.Environment = append(o.Environment, "OTTO_PRIVATE_PROXY_DELIVERIES="+marker)
			gw, e := StartProxy(context.Background(), k, ProxyMutating, o)
			if e != nil {
				t.Fatal(e)
			}
			defer gw.Close()
			base := "/api/v1/namespaces/ns/pods/p:9000/proxy/"
			if _, e = gw.Request(context.Background(), "GET", base+"warm", nil, nil, time.Second, 100); e != nil {
				t.Fatal(e)
			}
			_, e = gw.Request(context.Background(), tc.method, base+"drop", [][2]string{{"Idempotency-Key", "private-fixture"}}, tc.body, time.Second, 100)
			if e == nil {
				t.Fatal("dropped reply reported success")
			}
			raw, e := os.ReadFile(marker)
			if e != nil || len(raw) != 1 {
				t.Fatal("transport replayed a delivered request", string(raw), e)
			}
		})
	}
}

func TestProxyAcquiresConnectionBeforeRequestValidation(t *testing.T) {
	c := newUnixHTTPClient(filepath.Join(t.TempDir(), "missing-socket"))
	defer c.CloseIdleConnections()
	g := &KubeProxy{transport: c, process: &logProcess{ctx: context.Background()}}
	for _, tc := range []struct {
		path    string
		headers [][2]string
	}{
		{"/fixture", [][2]string{{"Invalid Header", "x"}}},
		{"/%zz", nil},
	} {
		_, err := g.Request(context.Background(), "POST", tc.path, tc.headers, nil, time.Second, 100)
		errorKind(t, err, core.Upstream)
		if !strings.Contains(err.Error(), "kubectl proxy socket:") {
			t.Fatal("request validation masked earlier socket failure", err)
		}
	}
}

func TestProxyPreservesSourceRawRequestTarget(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "ok8s-target-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "s")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		reader := bufio.NewReader(conn)
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			parts := strings.Split(strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r"), " ")
			if len(parts) != 3 {
				return
			}
			for {
				header, err := reader.ReadString('\n')
				if err != nil {
					return
				}
				if header == "\r\n" {
					break
				}
			}
			target := parts[1]
			fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n%s", len(target), target)
		}
	}()
	client := newUnixHTTPClient(socket)
	defer func() { client.CloseIdleConnections(); <-done }()
	g := &KubeProxy{transport: client, process: &logProcess{ctx: context.Background()}}
	for _, path := range []string{`/api/v1/namespaces/ns/pods/p:9000/proxy/wire/é?x=é`, `/api/v1/namespaces/ns/pods/p:9000/proxy/wire/%zz`, `/api/v1/namespaces/ns/pods/p:9000/proxy/wire/{"x":1}|[a]`} {
		raw, err := g.Request(context.Background(), "GET", path, nil, nil, time.Second, 4096)
		if err != nil || string(raw.Body) != path {
			t.Fatal("source URI bytes changed", string(raw.Body), path, err)
		}
	}
}
