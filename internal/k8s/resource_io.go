package k8s

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/serdejson"
)

const ListPage = 500
const MaxPageBytes = 64 << 20
const PageTimeout = 30 * time.Second

type RawResponse struct {
	Status    int
	Headers   [][2]string
	Body      []byte
	Truncated bool
}

// Gateway is implemented by an owned kubectl Unix-socket proxy. Supplying nil
// retains the source kubectl fallback; it never fabricates list success.
type Gateway interface {
	Request(context.Context, string, string, [][2]string, []byte, time.Duration, int) (RawResponse, error)
}

func strictGatewayJSON(raw []byte, prefix string) (any, error) {
	normalized, e := serdejson.ParseValue(raw)
	if e != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: prefix + e.Error()}
	}
	decoder := json.NewDecoder(bytes.NewReader(normalized))
	decoder.UseNumber()
	var out any
	if e = decoder.Decode(&out); e != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: prefix + e.Error()}
	}
	return out, nil
}

func EncodeQuery(s string) string {
	var b strings.Builder
	for _, v := range []byte(s) {
		if asciiAlnum(v) || v == '-' || v == '_' || v == '.' || v == '~' {
			b.WriteByte(v)
		} else {
			fmt.Fprintf(&b, "%%%02X", v)
		}
	}
	return b.String()
}
func APICollectionPath(kind Kind, ns *string) *string {
	prefix, plural := "", kind.KubectlResource()
	switch kind {
	case Pods, Services, ConfigMaps, Secrets, PVCs, Events:
		prefix = "/api/v1"
	case Deployments, StatefulSets, DaemonSets, ReplicaSets:
		prefix = "/apis/apps/v1"
	case Jobs, CronJobs:
		prefix = "/apis/batch/v1"
	case Ingresses:
		prefix = "/apis/networking.k8s.io/v1"
	case HPAs:
		prefix = "/apis/autoscaling/v2"
	case Rollouts, Applications:
		prefix = "/apis/argoproj.io/v1alpha1"
	default:
		return nil
	}
	if kind == Rollouts {
		plural = "rollouts"
	}
	if kind == Applications {
		plural = "applications"
	}
	if ns != nil && trim(*ns) != "" {
		n := trim(*ns)
		if !isDNSName(n) {
			return nil
		}
		return optional(prefix + "/namespaces/" + n + "/" + plural)
	}
	return optional(prefix + "/" + plural)
}
func nsFlags(kind Kind, ns *string) []string {
	if !kind.Namespaced() {
		return []string{}
	}
	if ns != nil && trim(*ns) != "" {
		return []string{"-n", trim(*ns)}
	}
	return []string{"-A"}
}
func listGateway(ctx context.Context, gateway Gateway, path string, kind Kind, label, q *string) ([]Row, error) {
	out := []Row{}
	cont := ""
	for {
		url := path + fmt.Sprintf("?limit=%d", ListPage)
		if label != nil && trim(*label) != "" {
			url += "&labelSelector=" + EncodeQuery(trim(*label))
		}
		if cont != "" {
			url += "&continue=" + EncodeQuery(cont)
		}
		response, e := gateway.Request(ctx, "GET", url, [][2]string{{"accept", "application/json"}}, nil, PageTimeout, MaxPageBytes)
		if e != nil {
			return nil, e
		}
		if response.Status != 200 || response.Truncated {
			suffix := ""
			if response.Truncated {
				suffix = " (truncated)"
			}
			return nil, core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("list gateway: HTTP %d%s", response.Status, suffix)}
		}
		list, e := strictGatewayJSON(response.Body, "list gateway: bad JSON: ")
		if e != nil {
			return nil, e
		}
		now := chronotime.Now()
		for _, item := range arrAt(list, "/items") {
			row := Normalize(kind, item, now)
			if q == nil || MatchesQuery(row, *q) {
				out = append(out, row)
			}
		}
		cont = strAt(list, "/metadata/continue")
		if cont == "" {
			return out, nil
		}
	}
}
func podMetricsGateway(ctx context.Context, gateway Gateway, ns *string) ([]PodMetrics, error) {
	path := "/apis/metrics.k8s.io/v1beta1/pods"
	if ns != nil && trim(*ns) != "" {
		n := trim(*ns)
		if !isDNSName(n) {
			return nil, core.Error{Kind: core.Invalid, Detail: "invalid namespace"}
		}
		path = "/apis/metrics.k8s.io/v1beta1/namespaces/" + n + "/pods"
	}
	response, e := gateway.Request(ctx, "GET", path, nil, nil, PageTimeout, MaxPageBytes)
	if e != nil {
		return nil, e
	}
	if response.Status != 200 || response.Truncated {
		return nil, core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("metrics gateway: HTTP %d", response.Status)}
	}
	list, e := strictGatewayJSON(response.Body, "metrics gateway: bad JSON: ")
	if e != nil {
		return nil, e
	}
	return ParsePodMetrics(list), nil
}
func ListResources(ctx context.Context, k *Kubectl, gateway Gateway, kind Kind, ns, label, q *string, metricsServer bool) ([]Row, bool, error) {
	var rows []Row
	gatewayOK := false
	if gateway != nil {
		if path := APICollectionPath(kind, ns); path != nil {
			var e error
			rows, e = listGateway(ctx, gateway, *path, kind, label, q)
			if e == nil {
				gatewayOK = true
			} else {
				slog.Debug("k8s list gateway failed, using kubectl", "error", e)
			}
		}
	}
	if !gatewayOK {
		args := append([]string{"get", kind.KubectlResource(), "-o", "json"}, nsFlags(kind, ns)...)
		if label != nil && trim(*label) != "" {
			args = append(args, "-l", trim(*label))
		}
		out, e := k.Run(ctx, args...)
		if e != nil {
			return nil, false, e
		}
		list, e := ParseJSON(out.Stdout)
		if e != nil {
			return nil, false, e
		}
		rows = []Row{}
		now := chronotime.Now()
		for _, item := range arrAt(list, "/items") {
			row := Normalize(kind, item, now)
			if q == nil || MatchesQuery(row, *q) {
				rows = append(rows, row)
			}
		}
	}
	hasMetrics := false
	if kind == Pods && metricsServer && len(rows) > 0 {
		var metrics []PodMetrics
		var e error
		if gatewayOK {
			metrics, e = podMetricsGateway(ctx, gateway, ns)
			if e != nil {
				metrics, e = PodMetricsFor(ctx, k, ns)
			}
		} else {
			metrics, e = PodMetricsFor(ctx, k, ns)
		}
		if e == nil {
			MergePodMetrics(rows, metrics)
			hasMetrics = true
		}
	}
	return rows, hasMetrics, nil
}
func PodMetricsFor(ctx context.Context, k *Kubectl, ns *string) ([]PodMetrics, error) {
	path := "/apis/metrics.k8s.io/v1beta1/pods"
	if ns != nil && trim(*ns) != "" {
		path = "/apis/metrics.k8s.io/v1beta1/namespaces/" + trim(*ns) + "/pods"
	}
	v, e := k.JSON(ctx, "get", "--raw", path)
	if e != nil {
		return nil, e
	}
	return ParsePodMetrics(v), nil
}
func OnePodMetrics(ctx context.Context, k *Kubectl, ns, pod string) (*PodMetrics, error) {
	if !isDNSName(ns) || !isDNSName(pod) {
		return nil, core.Error{Kind: core.Invalid, Detail: "invalid namespace or pod name"}
	}
	v, e := k.JSON(ctx, "get", "--raw", "/apis/metrics.k8s.io/v1beta1/namespaces/"+ns+"/pods/"+pod)
	if e != nil {
		var d core.Error
		if errors.As(e, &d) && d.Kind == core.NotFound && strings.Contains(d.Detail, "podmetrics") {
			return nil, nil
		}
		return nil, e
	}
	rows := ParsePodMetrics(map[string]any{"items": []any{v}})
	if len(rows) == 0 {
		return nil, nil
	}
	return &rows[0], nil
}
func Metrics(ctx context.Context, k *Kubectl, ns, pod *string) ([]PodMetrics, bool, error) {
	var rows []PodMetrics
	var e error
	if pod != nil && trim(*pod) != "" {
		if ns == nil || trim(*ns) == "" {
			return nil, false, core.Error{Kind: core.Invalid, Detail: "pod needs ns"}
		}
		p, err := OnePodMetrics(ctx, k, trim(*ns), trim(*pod))
		e = err
		rows = []PodMetrics{}
		if p != nil {
			rows = append(rows, *p)
		}
	} else {
		rows, e = PodMetricsFor(ctx, k, ns)
	}
	if e == nil {
		return rows, true, nil
	}
	var d core.Error
	if errors.As(e, &d) && (d.Kind == core.Forbidden || d.Kind == core.Invalid) {
		return nil, false, e
	}
	slog.Debug("metrics unavailable", "error", e)
	return []PodMetrics{}, false, nil
}
func NodesFor(ctx context.Context, k *Kubectl, metricsServer bool) ([]NodeRow, error) {
	list, e := k.JSON(ctx, "get", "nodes", "-o", "json")
	if e != nil {
		return nil, e
	}
	now := chronotime.Now()
	rows := []NodeRow{}
	for _, item := range arrAt(list, "/items") {
		rows = append(rows, NormalizeNode(item, now))
	}
	if metricsServer {
		if list, e := k.JSON(ctx, "get", "--raw", "/apis/metrics.k8s.io/v1beta1/nodes"); e == nil {
			MergeNodeMetrics(rows, list)
		}
	}
	return rows, nil
}
func NamespacesFor(ctx context.Context, k *Kubectl) ([]NamespaceRow, error) {
	list, e := k.JSON(ctx, "get", "namespaces", "-o", "json")
	if e != nil {
		return nil, e
	}
	now := chronotime.Now()
	rows := []NamespaceRow{}
	for _, item := range arrAt(list, "/items") {
		rows = append(rows, NamespaceRow{Name: strAt(item, "/metadata/name"), Status: strAt(item, "/status/phase"), AgeSeconds: age(item, "/metadata/creationTimestamp", now)})
	}
	return rows, nil
}
func GetOne(ctx context.Context, k *Kubectl, kind Kind, ns *string, name string) (any, error) {
	args, e := getOneArgs(kind, ns, name)
	if e != nil {
		return nil, e
	}
	return k.JSON(ctx, args...)
}
func Containers(ctx context.Context, k *Kubectl, ns, name string) ([]ContainerRow, error) {
	pod, e := GetOne(ctx, k, Pods, &ns, name)
	if e != nil {
		return nil, e
	}
	return PodContainers(pod), nil
}

// ResourceDetailSections identifies the independently requested drawer data.
type ResourceDetailSections struct {
	Manifest bool
	Describe bool
	Events   bool
}

func allResourceDetailSections() ResourceDetailSections {
	return ResourceDetailSections{Manifest: true, Describe: true, Events: true}
}

// ParseResourceDetailSections validates the drawer query without retaining its UID hint.
func ParseResourceDetailSections(raw, uidHint *string) (ResourceDetailSections, error) {
	var sections ResourceDetailSections
	if raw != nil {
		for _, part := range strings.Split(*raw, ",") {
			switch part := strings.TrimSpace(part); part {
			case "":
			case "manifest":
				sections.Manifest = true
			case "describe":
				sections.Describe = true
			case "events":
				sections.Events = true
			default:
				return ResourceDetailSections{}, core.Error{Kind: core.Invalid, Detail: "unknown resource detail section '" + part + "'"}
			}
		}
	}
	if sections == (ResourceDetailSections{}) {
		sections = allResourceDetailSections()
	}
	// A hint is shape-checked only. Events selects by the admitted manifest.
	if uidHint != nil {
		if hint := strings.TrimSpace(*uidHint); hint != "" && !validResourceUID(hint) {
			return ResourceDetailSections{}, core.Error{Kind: core.Invalid, Detail: "invalid object uid"}
		}
	}
	return sections, nil
}

func (s ResourceDetailSections) names() []string {
	names := make([]string, 0, 3)
	if s.Manifest {
		names = append(names, "manifest")
	}
	if s.Describe {
		names = append(names, "describe")
	}
	if s.Events {
		names = append(names, "events")
	}
	return names
}

func validResourceUID(uid string) bool {
	if len(uid) == 0 || len(uid) > 128 {
		return false
	}
	for i := 0; i < len(uid); i++ {
		b := uid[i]
		if !(b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '-' || b == '_' || b == '.') {
			return false
		}
	}
	return true
}

func ResourceDetail(ctx context.Context, k *Kubectl, kind Kind, ns *string, name string) (map[string]any, error) {
	return ResourceDetailForSections(ctx, k, kind, ns, name, allResourceDetailSections())
}

func ResourceDetailForSections(ctx context.Context, k *Kubectl, kind Kind, ns *string, name string, sections ResourceDetailSections) (map[string]any, error) {
	if err := ValidateName("object", name); err != nil {
		return nil, err
	}
	var nsArgs []string
	if kind.Namespaced() {
		if ns == nil || trim(*ns) == "" {
			return nil, core.Error{Kind: core.Invalid, Detail: "ns is required for namespaced kinds"}
		}
		namespace := trim(*ns)
		if err := ValidateName("namespace", namespace); err != nil {
			return nil, err
		}
		nsArgs = []string{"--namespace=" + namespace}
	}
	var manifest any
	if sections.Manifest || sections.Events {
		var err error
		manifest, err = GetOne(ctx, k, kind, ns, name)
		if err != nil {
			return nil, err
		}
	}

	var describeWork sync.WaitGroup
	var description string
	var describeErr error
	if sections.Describe {
		describeWork.Add(1)
		go func() {
			defer describeWork.Done()
			args := append([]string{"describe", kind.KubectlResource()}, nsArgs...)
			args = append(args, "--", name)
			out, err := k.Run(ctx, args...)
			if err != nil {
				describeErr = err
				description = "(describe failed: " + err.Error() + ")"
			} else {
				description = SanitizeDescribe(kind, out.Stdout)
			}
		}()
	}

	events := []EventRow{}
	var eventsErr error
	if sections.Events {
		events, eventsErr = resourceDetailEvents(ctx, k, kind, nsArgs, name, manifest)
	}
	describeWork.Wait()

	result := map[string]any{"manifest": nil, "describe": description, "events": events, "sections": sections.names()}
	if sections.Manifest {
		result["manifest"] = SanitizeManifest(manifest)
	}
	if describeErr != nil {
		result["describe_error"] = describeErr.Error()
	}
	if eventsErr != nil {
		result["events_error"] = eventsErr.Error()
	}
	return result, nil
}

func resourceDetailEvents(ctx context.Context, k *Kubectl, kind Kind, nsArgs []string, name string, manifest any) ([]EventRow, error) {
	var selector string
	if uid := stringAt(manifest, "/metadata/uid"); uid != nil && validResourceUID(*uid) {
		selector = "involvedObject.uid=" + *uid
	} else if kind.Namespaced() {
		selector = "involvedObject.name=" + name
	} else {
		return []EventRow{}, core.Error{Kind: core.Invalid, Detail: "object uid unavailable; cluster-scoped events need the manifest uid"}
	}
	args := append([]string{"get", "events", "-o", "json"}, nsArgs...)
	args = append(args, "--field-selector", selector)
	list, err := k.JSON(ctx, args...)
	if err != nil {
		return []EventRow{}, err
	}
	return ParseEvents(list), nil
}

func SanitizeDescribe(kind Kind, text string) string {
	if kind != Secrets {
		return text
	}
	var out strings.Builder
	inData := false
	lines := strings.Split(text, "\n")
	if strings.HasSuffix(text, "\n") {
		lines = lines[:len(lines)-1]
	}
	for _, line := range lines {
		line = strings.TrimSuffix(line, "\r")
		if strings.HasPrefix(line, "Data") {
			inData = true
			out.WriteString("Data\n====\n<redacted>\n")
			continue
		}
		if inData && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "=") && trim(line) != "" && strings.Contains(line, ":") && !strings.Contains(line, "bytes") {
			inData = false
		}
		if !inData {
			out.WriteString(line)
			out.WriteByte('\n')
		}
	}
	return out.String()
}
