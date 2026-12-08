package monitor

import (
	"errors"
	"otto/internal/core"
	"otto/internal/k8s"
	"reflect"
	"strings"
	"testing"
)

func TestSourceMonitorSniffApplicationErrorsVersusAPIDenials(t *testing.T) {
	for _, tc := range []struct {
		status uint16
		body   string
		err    error
		want   SniffVerdict
	}{{404, `{"status":404,"error":"Not Found"}`, nil, ProxyWorks}, {500, "<html>boom</html>", nil, ProxyWorks}, {200, "{}", nil, ProxyWorks}, {403, `{"kind":"Status","reason":"Forbidden"}`, nil, APIDenied}, {401, `{"kind":"Status","reason":"Unauthorized"}`, nil, APIDenied}, {404, `{"kind":"Status","reason":"NotFound"}`, nil, Inconclusive}, {503, `{"kind":"Status","reason":"ServiceUnavailable"}`, nil, Inconclusive}, {0, "", errors.New("connect: refused"), APIDenied}, {0, "", errors.New("gateway timeout"), Inconclusive}, {0, "", errors.New("timed out"), Inconclusive}} {
		if got := VerdictFromGateway(tc.status, tc.body, tc.err); got != tc.want {
			t.Fatal(tc, got)
		}
	}
	// Generic Value parse is strict here; a corrupt Status does not prove RBAC denial.
	if got := VerdictFromGateway(403, `{"kind":"Status","reason":"Forbidden","x":"\ud800"}`, nil); got != ProxyWorks {
		t.Fatal(got)
	}
	for _, tc := range []struct {
		err  error
		want SniffVerdict
	}{{nil, ProxyWorks}, {core.Error{Kind: core.NotFound, Detail: "Error from server (NotFound): the server could not find the requested resource"}, ProxyWorks}, {core.Error{Kind: core.NotFound, Detail: `pods "x" not found`}, Inconclusive}, {core.Error{Kind: core.Forbidden, Detail: "cluster RBAC: forbidden"}, APIDenied}, {core.Error{Kind: core.Invalid, Detail: k8s.CredentialsRejectedMessage}, APIDenied}, {errors.New("connect refused"), Inconclusive}} {
		if got := VerdictFromKubectl(tc.err); got != tc.want {
			t.Fatal(tc, got)
		}
	}
}
func TestSourceMonitorSniffDecisionsAndSpread(t *testing.T) {
	for _, tc := range []struct {
		vs    []SniffVerdict
		want  TransportUsed
		cache bool
	}{{[]SniffVerdict{Inconclusive, ProxyWorks}, UsedProxy, true}, {[]SniffVerdict{Inconclusive, APIDenied}, UsedPortForward, true}, {[]SniffVerdict{ProxyWorks, APIDenied}, UsedProxy, true}, {[]SniffVerdict{Inconclusive, Inconclusive, Inconclusive}, UsedProxy, false}, {nil, UsedProxy, false}} {
		got, cache := DecideTransport(tc.vs)
		if got != tc.want || cache != tc.cache {
			t.Fatal(tc, got, cache)
		}
	}
	targets := make([]int, 150)
	for i := range targets {
		targets[i] = i
	}
	if !reflect.DeepEqual(SniffSample(targets), []int{0, 75, 149}) || len(SniffSample([]int{})) != 0 || !reflect.DeepEqual(SniffSample([]int{1}), []int{1}) || !reflect.DeepEqual(SniffSample([]int{1, 2, 3}), []int{1, 2, 3}) {
		t.Fatal("spread")
	}
	target := ScrapeTarget{Namespace: "mscasino", Pod: "auditlog-1", Port: 9000}
	if ScrapeProxyPath(target, "/actuator/info") != "/api/v1/namespaces/mscasino/pods/auditlog-1:9000/proxy/actuator/info" {
		t.Fatal(target)
	}
}
func TestSourceMonitorProbePortGroupingClonesInputs(t *testing.T) {
	p := uint16(9000)
	q := uint16(8080)
	metric := "original"
	probes := []Probe{{Name: "a", Port: &p, Include: []string{"metric*"}, Mappings: []Mapping{{Field: "x", Metric: &metric}}}, {Name: "b"}, {Name: "c", Port: &q}}
	grouped, unresolved := GroupByPort(probes, &p)
	if len(grouped[9000]) != 2 || len(grouped[8080]) != 1 || len(unresolved) != 0 {
		t.Fatal(grouped, unresolved)
	}
	grouped[9000][0].Include[0] = "changed"
	*grouped[9000][0].Mappings[0].Metric = "changed"
	*grouped[9000][0].Port = 1
	if probes[0].Include[0] != "metric*" || *probes[0].Mappings[0].Metric != "original" || *probes[0].Port != 9000 {
		t.Fatal("borrowed source Probe clone")
	}
	grouped, unresolved = GroupByPort([]Probe{{Name: "b"}}, nil)
	if len(grouped) != 0 || !reflect.DeepEqual(unresolved, []string{"b"}) {
		t.Fatal(grouped, unresolved)
	}
	// A declared zero port is still resolved here; validation occurs earlier.
	zero := uint16(0)
	grouped, _ = GroupByPort([]Probe{{Name: "zero", Port: &zero}}, nil)
	if len(grouped[0]) != 1 {
		t.Fatal(grouped)
	}
}
func TestSourceMonitorProbeBodyCutAtUTF8Boundary(t *testing.T) {
	for _, tc := range []struct {
		s    string
		max  int
		want string
	}{{"éé", 3, "é"}, {"aé", 2, "a"}, {"x", 3, "x"}, {"x", 0, ""}, {strings.Repeat("�", 3), 5, "�"}} {
		if got := CutBodyAtCharBoundary(tc.s, tc.max); got != tc.want {
			t.Fatal(tc, got)
		}
	}
}
