package k8s

import (
	"context"
	"encoding/base64"
	"fmt"
	"otto/internal/core"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestPodHTTPSourcePaths(t *testing.T) {
	for _, p := range []string{"/actuator/loggers", "/actuator/loggers/com.acme.Foo", "/q?x=1&y=a%20b", "/a?next=%2f&dot=%2e%2e", "/..a", "/a..", "/é"} {
		if e := ValidatePodHTTPPath(p); e != nil {
			t.Fatal(p, e)
		}
	}
	for _, p := range []string{"actuator", "/a/../b", "/..", "http://evil/x", "//evil/x", "/a b", "/a\r\nX: y", "/a#frag", "/actuator/loggers/{{logger}}", "/a/%2e%2e/b", "/a%2Fb", "/prefix%2e%2eend", "/a\u2003b", "/a\x7f", "/" + strings.Repeat("a", 2048)} {
		if e := ValidatePodHTTPPath(p); e == nil {
			t.Fatal("accepted", p)
		}
	}
}
func TestPodHTTPSourceValidationAndOrdering(t *testing.T) {
	req := PodHTTPRequest{Namespace: " shop ", Pod: optional(" api-1 "), Port: 8081, Method: "get", Path: " /actuator/health "}
	v, e := ValidatePodHTTP(req)
	if e != nil {
		t.Fatal(e)
	}
	if v.Namespace != "shop" || v.Target.Name != "api-1" || v.Target.Kind != "" || v.Mutating() || v.Timeout != 10*time.Second || v.Concurrency != 4 || v.Body != nil {
		t.Fatal(v)
	}
	invalid := []PodHTTPRequest{}
	r := req
	r.Pod = nil
	invalid = append(invalid, r)
	r = req
	r.Workload = &WorkloadRef{Kind: "deployment", Name: "api"}
	invalid = append(invalid, r)
	r = req
	r.Pod = nil
	r.Workload = &WorkloadRef{Kind: "cronjob", Name: "x"}
	invalid = append(invalid, r)
	r = req
	r.Port = 70000
	invalid = append(invalid, r)
	r = req
	r.Method = "TRACE"
	invalid = append(invalid, r)
	r = req
	r.Body = optional("x")
	invalid = append(invalid, r)
	r = req
	r.Namespace = "Bad NS"
	invalid = append(invalid, r)
	r = req
	r.Pod = optional("-bad")
	invalid = append(invalid, r)
	for _, bad := range invalid {
		if _, e := ValidatePodHTTP(bad); e == nil {
			t.Fatal("accepted", bad)
		}
	}
	r = req
	r.Pod = nil
	r.Workload = &WorkloadRef{Kind: "deploy", Name: " api "}
	r.Method = " post "
	r.Body = optional(`{"configuredLevel":"DEBUG"}`)
	r.TimeoutMS = uint64p(999999)
	r.MaxConcurrency = uint64p(99)
	v, e = ValidatePodHTTP(r)
	if e != nil || v.Target.Kind != Deployments || v.Target.Name != "api" || !v.Mutating() || v.Timeout != 30*time.Second || v.Concurrency != 8 {
		t.Fatal(v, e)
	}
	r = req
	r.TimeoutMS = uint64p(0)
	r.MaxConcurrency = uint64p(0)
	r.Pod = optional("a..b")
	r.Body = optional("")
	v, e = ValidatePodHTTP(r)
	if e != nil || v.Timeout != 500*time.Millisecond || v.Concurrency != 1 || v.Body != nil {
		t.Fatal(v, e)
	}
	// Source body size rejection precedes GET-body rejection.
	r = req
	r.Body = optional(strings.Repeat("x", PodHTTPMaxRequestBody+1))
	if _, e = ValidatePodHTTP(r); e == nil || !strings.Contains(e.Error(), "request body over 1 MiB") {
		t.Fatal(e)
	}
}
func uint64p(v uint64) *uint64 { return &v }
func TestPodHTTPMethodUsesASCIIOnlyCaseMapping(t *testing.T) {
	if _, err := ParsePodHTTPMethod("poſt"); err == nil {
		t.Fatal("Unicode case fold accepted a non-source method")
	}
}
func TestPodHTTPSourceHeaders(t *testing.T) {
	good := map[string]string{"Accept": "text/plain", " X-Trace ": "1", "X-Control": "\x01"}
	got, e := ValidatePodHTTPHeaders(good)
	if e != nil || !reflect.DeepEqual(got, [][2]string{{"X-Trace", "1"}, {"Accept", "text/plain"}, {"X-Control", "\x01"}}) {
		t.Fatal(got, e)
	}
	for _, pair := range [][2]string{{"Bad Name", "x"}, {"Host", "evil"}, {"Content-Length", "1"}, {"X-Ok", "a\r\nInjected: 1"}, {"TE", "trailers"}, {"X-Null", "\x00"}, {strings.Repeat("a", 129), "x"}, {"X-Large", strings.Repeat("x", 8193)}} {
		if _, e := ValidatePodHTTPHeaders(map[string]string{pair[0]: pair[1]}); e == nil {
			t.Fatal(pair[0])
		}
	}
	headers := map[string]string{}
	for i := 0; i < 33; i++ {
		headers[string(rune('A'+i))] = "x"
	}
	if _, e := ValidatePodHTTPHeaders(headers); e == nil {
		t.Fatal("header count")
	}
	redacted := RedactPodHTTPHeaders(map[string]string{"Authorization": "Bearer abc", "set-cookie": "s=1", "Cookie": "s=1", "X-Api-Key": "private", "content-type": "application/json"})
	if redacted["Authorization"] != "[redacted]" || redacted["set-cookie"] != "[redacted]" || redacted["Cookie"] != "[redacted]" || redacted["X-Api-Key"] != "[redacted]" || redacted["content-type"] != "application/json" {
		t.Fatal(redacted)
	}
}
func TestPodHTTPSourceEncodingAndConfirmation(t *testing.T) {
	for _, tc := range []struct {
		bytes             []byte
		cut               bool
		text              string
		base64, truncated bool
	}{
		{[]byte(`{"ok":true}`), false, `{"ok":true}`, false, false},
		{[]byte(strings.Repeat("a", PodHTTPMaxBody+10)), false, strings.Repeat("a", PodHTTPMaxBody), false, true},
		{[]byte{255, 254, 0}, false, base64.StdEncoding.EncodeToString([]byte{255, 254, 0}), true, false},
		{append([]byte(strings.Repeat("a", PodHTTPMaxBody-1)), []byte("é")...), false, strings.Repeat("a", PodHTTPMaxBody-1), false, true},
		{[]byte{255, 0xc3}, true, base64.StdEncoding.EncodeToString([]byte{255, 0xc3}), true, true},
		{[]byte{'a', 0xc3}, true, "a", false, true},
		{[]byte{'a', 0xc3}, false, base64.StdEncoding.EncodeToString([]byte{'a', 0xc3}), true, false},
	} {
		s, b, c := EncodePodHTTPBody(tc.bytes, tc.cut)
		if s != tc.text || b != tc.base64 || c != tc.truncated {
			t.Fatal(len(s), b, c)
		}
	}
	if !PodHTTPNeedsConfirm("prod", true, nil, "api") || !PodHTTPNeedsConfirm("prod", true, optional("apx"), "api") || PodHTTPNeedsConfirm("prod", true, optional(" api "), "api") || PodHTTPNeedsConfirm("prod", false, nil, "api") || PodHTTPNeedsConfirm("staging", true, nil, "api") || PodHTTPNeedsConfirm("dev", true, nil, "api") {
		t.Fatal("confirmation")
	}
	if got := PodHTTPBodySHA256([]byte("abc")); got == nil || *got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatal(got)
	}
	if PodHTTPBodySHA256(nil) != nil {
		t.Fatal("absent body hash")
	}
	if got := PodHTTPBodySHA256([]byte{}); got == nil || *got != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" {
		t.Fatal(got)
	}
}
func TestPodHTTPSourcePodNamesAndFallbackClassification(t *testing.T) {
	raw := map[string]any{"items": []any{
		map[string]any{"metadata": map[string]any{"name": "b"}, "status": map[string]any{"phase": "Running"}},
		map[string]any{"metadata": map[string]any{"name": "a"}, "status": map[string]any{"phase": "Pending"}},
		map[string]any{"metadata": map[string]any{"name": "c", "deletionTimestamp": nil}, "status": map[string]any{"phase": "Running"}},
		map[string]any{"metadata": map[string]any{"name": "d"}, "status": map[string]any{"phase": "Running"}},
	}}
	if got := RunningPodNames(raw); !reflect.DeepEqual(got, []string{"b", "d"}) {
		t.Fatal(got)
	}
	body := []byte(`{"kind":"Status","message":"pods/proxy forbidden"}`)
	if !PodProxyRefused(403, body) || !PodProxyRefused(405, body) || PodProxyRefused(200, body) || PodProxyRefused(403, []byte("app says no")) || PodProxyRefused(403, []byte(`{"kind": "Status","message":"proxy"}`)) || PodProxyRefused(403, append([]byte(strings.Repeat("x", 4096)), body...)) {
		t.Fatal("refusal")
	}
	for _, s := range []string{"kubectl proxy socket: closed", "kubectl proxy handshake: no", "proxy request: bad"} {
		if !PodProxyFailedBeforeSend(s) {
			t.Fatal(s)
		}
	}
	for _, s := range []string{"kubectl proxy: EOF", "read body: unexpected EOF", "timeout"} {
		if PodProxyFailedBeforeSend(s) {
			t.Fatal(s)
		}
	}
}

func TestPodHTTPResolveWorkloadUsesSourceSelectorOrderingAndLimits(t *testing.T) {
	ctx := context.Background()
	calls := 0
	k := newPodHTTPFixtureKubectl("private-kubectl", Cluster{ContextName: "ctx"}, nil, executorFunc(func(_ context.Context, inv Invocation) (CLIOutput, error) {
		calls++
		switch calls {
		case 1:
			assertStep(t, inv.Args, append(BaseArgs(Cluster{ContextName: "ctx"}), "get", "deployments/api", "-n", "shop", "-o", "json"))
			return CLIOutput{Stdout: `{"spec":{"selector":{"matchLabels":{"z":"2","a":"1"}}}}`}, nil
		case 2:
			assertStep(t, inv.Args, append(BaseArgs(Cluster{ContextName: "ctx"}), "get", "pods", "-n", "shop", "-l", "a=1,z=2", "-o", "json"))
			return CLIOutput{Stdout: `{"items":[{"metadata":{"name":"z"},"status":{"phase":"Running"}},{"metadata":{"name":"a"},"status":{"phase":"Running"}},{"metadata":{"name":"x","deletionTimestamp":null},"status":{"phase":"Running"}}]}`}, nil
		}
		t.Fatal("unexpected CLI", inv)
		return CLIOutput{}, nil
	}))
	got, e := ResolvePodHTTPPods(ctx, k, "shop", PodHTTPTarget{Name: "pod"})
	if e != nil || !reflect.DeepEqual(got, []string{"pod"}) || calls != 0 {
		t.Fatal(got, e, calls)
	}
	got, e = ResolvePodHTTPPods(ctx, k, "shop", PodHTTPTarget{Kind: Deployments, Name: "api"})
	if e != nil || !reflect.DeepEqual(got, []string{"a", "z"}) || calls != 2 {
		t.Fatal(got, e, calls)
	}
	for _, count := range []int{0, 51} {
		k := newPodHTTPFixtureKubectl("private-kubectl", Cluster{}, nil, executorFunc(func(_ context.Context, inv Invocation) (CLIOutput, error) {
			if strings.Contains(strings.Join(inv.Args, " "), "deployments/api") {
				return CLIOutput{Stdout: `{"spec":{"selector":{"matchLabels":{"a":"1"}}}}`}, nil
			}
			items := []string{}
			for i := 0; i < count; i++ {
				items = append(items, fmt.Sprintf(`{"metadata":{"name":"p%d"},"status":{"phase":"Running"}}`, i))
			}
			return CLIOutput{Stdout: `{"items":[` + strings.Join(items, ",") + `]}`}, nil
		}))
		_, e := ResolvePodHTTPPods(ctx, k, "shop", PodHTTPTarget{Kind: Deployments, Name: "api"})
		kind := core.NotFound
		if count > 0 {
			kind = core.Invalid
		}
		errorKind(t, e, kind)
	}
}

func newPodHTTPFixtureKubectl(program string, cluster Cluster, env [][2]string, executor Executor) *Kubectl {
	k := NewKubectl(program, cluster, env)
	k.Executor = executor
	return k
}
