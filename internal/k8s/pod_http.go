package k8s

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"otto/internal/core"
)

const PodHTTPMaxBody = 256 * 1024
const PodHTTPMaxRequestBody = 1024 * 1024
const PodHTTPMaxPods = 50
const PodHTTPDefaultTimeoutMS uint64 = 10000
const PodHTTPMaxTimeoutMS uint64 = 30000
const PodHTTPDefaultConcurrency uint64 = 4
const PodHTTPMaxConcurrency uint64 = 8

type WorkloadRef struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}
type PodHTTPRequest struct {
	Namespace      string            `json:"namespace"`
	Pod            *string           `json:"pod"`
	Workload       *WorkloadRef      `json:"workload"`
	Port           uint32            `json:"port"`
	Method         string            `json:"method"`
	Path           string            `json:"path"`
	Headers        map[string]string `json:"headers"`
	Body           *string           `json:"body"`
	TimeoutMS      *uint64           `json:"timeout_ms"`
	MaxConcurrency *uint64           `json:"max_concurrency"`
	ConfirmName    *string           `json:"confirm_name"`
}
type PodHTTPResult struct {
	Pod        string            `json:"pod"`
	Status     *uint16           `json:"status"`
	DurationMS uint64            `json:"duration_ms"`
	Headers    map[string]string `json:"headers"`
	Body       string            `json:"body"`
	BodyBase64 bool              `json:"body_base64"`
	Truncated  bool              `json:"truncated"`
	Error      *string           `json:"error"`
	Via        string            `json:"via"`
}
type PodHTTPResponse struct {
	Results    []PodHTTPResult `json:"results"`
	TargetName string          `json:"target_name"`
	Mutating   bool            `json:"mutating"`
}

// An empty Kind denotes a single pod, otherwise Kind is an allowed workload.
type PodHTTPTarget struct {
	Kind Kind
	Name string
}
type ValidatedPodHTTP struct {
	Namespace    string
	Target       PodHTTPTarget
	Port         uint16
	Method, Path string
	Headers      [][2]string
	Body         []byte
	Timeout      time.Duration
	Concurrency  int
}

func (v ValidatedPodHTTP) Mutating() bool { return v.Method != "GET" }
func ParsePodHTTPMethod(m string) (string, error) {
	m = asciiLower(trim(m))
	switch m {
	case "get", "post", "put", "patch", "delete":
		return strings.ToUpper(m), nil
	}
	return "", core.Error{Kind: core.Invalid, Detail: "method must be GET, POST, PUT, PATCH or DELETE"}
}
func ValidatePodHTTPPath(p string) error {
	bad := func(why string) error { return core.Error{Kind: core.Invalid, Detail: "invalid path: " + why} }
	if !strings.HasPrefix(p, "/") {
		return bad("must start with /")
	}
	if len(p) > 2048 {
		return bad("too long")
	}
	if strings.Contains(p, "://") || strings.HasPrefix(p, "//") {
		return bad("must not carry a scheme or host")
	}
	for _, r := range p {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return bad("must not contain whitespace or control characters")
		}
	}
	if strings.Contains(p, "#") {
		return bad("must not contain a fragment")
	}
	if strings.Contains(p, "{{") || strings.Contains(p, "}}") {
		return bad("fill in the template variables first")
	}
	path, _, _ := strings.Cut(p, "?")
	for _, segment := range strings.Split(path, "/") {
		if segment == ".." {
			return bad("must not contain .. or encoded slashes")
		}
	}
	lower := asciiLower(path)
	if strings.Contains(lower, "%2e%2e") || strings.Contains(lower, "%2f") {
		return bad("must not contain .. or encoded slashes")
	}
	return nil
}
func ValidatePodHTTPHeaders(headers map[string]string) ([][2]string, error) {
	if len(headers) > 32 {
		return nil, core.Error{Kind: core.Invalid, Detail: "at most 32 headers"}
	}
	keys := make([]string, 0, len(headers))
	for k := range headers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([][2]string, 0, len(keys))
	for _, key := range keys {
		k, v := trim(key), headers[key]
		valid := k != "" && len(k) <= 128
		for _, b := range []byte(k) {
			if !strings.ContainsRune("!#$%&'*+-.^_`|~0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ", rune(b)) {
				valid = false
			}
		}
		if !valid {
			return nil, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("invalid header name '%s'", k)}
		}
		switch asciiLower(k) {
		case "host", "content-length", "transfer-encoding", "connection", "upgrade", "te":
			return nil, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("header '%s' cannot be set", k)}
		}
		if len(v) > 8192 || strings.ContainsAny(v, "\r\n\x00") {
			return nil, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("invalid value for header '%s'", k)}
		}
		out = append(out, [2]string{k, v})
	}
	return out, nil
}
func validPodHTTPObjectName(n string) bool {
	if n == "" || len(n) > 253 || strings.HasPrefix(n, "-") || strings.HasPrefix(n, ".") || strings.HasSuffix(n, "-") || strings.HasSuffix(n, ".") {
		return false
	}
	for _, b := range []byte(n) {
		if !(b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '-' || b == '.') {
			return false
		}
	}
	return true
}
func PodHTTPWorkloadKind(kind string) (Kind, error) {
	k, _ := ParseKind(kind)
	switch k {
	case Deployments, StatefulSets, DaemonSets, ReplicaSets, Jobs:
		return k, nil
	}
	return "", core.Error{Kind: core.Invalid, Detail: "workload kind must be deployment, statefulset, daemonset, replicaset or job"}
}
func ValidatePodHTTP(req PodHTTPRequest) (ValidatedPodHTTP, error) {
	v := ValidatedPodHTTP{Namespace: trim(req.Namespace)}
	scope, err := NamespaceScope(&v.Namespace)
	if err != nil {
		return v, err
	}
	if scope == nil {
		return v, core.Error{Kind: core.Invalid, Detail: "namespace is required"}
	}
	switch {
	case req.Pod != nil && req.Workload == nil:
		v.Target.Name = trim(*req.Pod)
		if !validPodHTTPObjectName(v.Target.Name) {
			return v, core.Error{Kind: core.Invalid, Detail: "invalid pod name"}
		}
	case req.Pod == nil && req.Workload != nil:
		v.Target.Kind, err = PodHTTPWorkloadKind(req.Workload.Kind)
		if err != nil {
			return v, err
		}
		v.Target.Name = trim(req.Workload.Name)
		if !validPodHTTPObjectName(v.Target.Name) {
			return v, core.Error{Kind: core.Invalid, Detail: "invalid workload name"}
		}
	default:
		return v, core.Error{Kind: core.Invalid, Detail: "set exactly one of pod or workload"}
	}
	if req.Port == 0 || req.Port > 65535 {
		return v, core.Error{Kind: core.Invalid, Detail: "port must be 1-65535"}
	}
	v.Port = uint16(req.Port)
	v.Method, err = ParsePodHTTPMethod(req.Method)
	if err != nil {
		return v, err
	}
	v.Path = trim(req.Path)
	if err = ValidatePodHTTPPath(v.Path); err != nil {
		return v, err
	}
	v.Headers, err = ValidatePodHTTPHeaders(req.Headers)
	if err != nil {
		return v, err
	}
	if req.Body != nil {
		if len(*req.Body) > PodHTTPMaxRequestBody {
			return v, core.Error{Kind: core.PayloadTooLarge, Detail: "request body over 1 MiB"}
		}
		if v.Method == "GET" && len(*req.Body) > 0 {
			return v, core.Error{Kind: core.Invalid, Detail: "a GET request has no body"}
		}
		if len(*req.Body) > 0 {
			v.Body = []byte(*req.Body)
		}
	}
	timeout := PodHTTPDefaultTimeoutMS
	if req.TimeoutMS != nil {
		timeout = *req.TimeoutMS
	}
	timeout = max(uint64(500), min(timeout, PodHTTPMaxTimeoutMS))
	v.Timeout = time.Duration(timeout) * time.Millisecond
	concurrency := PodHTTPDefaultConcurrency
	if req.MaxConcurrency != nil {
		concurrency = *req.MaxConcurrency
	}
	v.Concurrency = int(max(uint64(1), min(concurrency, PodHTTPMaxConcurrency)))
	return v, nil
}
func PodHTTPNeedsConfirm(environment string, mutating bool, confirm *string, target string) bool {
	return environment == "prod" && mutating && (confirm == nil || trim(*confirm) != target)
}
func IsPodHTTPSecretHeader(name string) bool {
	switch asciiLower(name) {
	case "authorization", "proxy-authorization", "cookie", "set-cookie", "x-api-key":
		return true
	}
	return false
}
func RedactPodHTTPHeaders(headers map[string]string) map[string]string {
	out := make(map[string]string, len(headers))
	for k, v := range headers {
		if IsPodHTTPSecretHeader(k) {
			v = "[redacted]"
		}
		out[k] = v
	}
	return out
}
func EncodePodHTTPBody(raw []byte, truncated bool) (string, bool, bool) {
	if len(raw) > PodHTTPMaxBody {
		raw = raw[:PodHTTPMaxBody]
		truncated = true
	}
	if utf8.Valid(raw) {
		return string(raw), false, truncated
	}
	if truncated {
		for i := 0; i < len(raw); {
			r, n := utf8.DecodeRune(raw[i:])
			if r == utf8.RuneError && n == 1 {
				if !utf8.FullRune(raw[i:]) {
					return string(raw[:i]), false, true
				}
				break
			}
			i += n
		}
	}
	return base64.StdEncoding.EncodeToString(raw), true, truncated
}
func PodHTTPBodySHA256(body []byte) *string {
	if body == nil {
		return nil
	}
	sum := sha256.Sum256(body)
	return optional(hex.EncodeToString(sum[:]))
}
func RunningPodNames(list any) []string {
	names := []string{}
	for _, pod := range arrAt(list, "/items") {
		if strAt(pod, "/status/phase") != "Running" {
			continue
		}
		if _, exists := valueAt(pod, "/metadata/deletionTimestamp"); exists {
			continue
		}
		if name := stringAt(pod, "/metadata/name"); name != nil {
			names = append(names, *name)
		}
	}
	return names
}
func ResolvePodHTTPPods(ctx context.Context, k *Kubectl, ns string, target PodHTTPTarget) ([]string, error) {
	if target.Kind == "" {
		return []string{target.Name}, nil
	}
	item, err := k.JSON(ctx, "get", target.Kind.KubectlResource()+"/"+target.Name, "-n", ns, "-o", "json")
	if err != nil {
		return nil, err
	}
	selector := LabelSelector(item)
	if selector == nil {
		return nil, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("%s %s has no label selector", target.Kind, target.Name)}
	}
	list, err := k.JSON(ctx, "get", "pods", "-n", ns, "-l", *selector, "-o", "json")
	if err != nil {
		return nil, err
	}
	names := RunningPodNames(list)
	sort.Strings(names)
	if len(names) == 0 {
		return nil, core.Error{Kind: core.NotFound, Detail: fmt.Sprintf("no running pods for %s %s", target.Kind, target.Name)}
	}
	if len(names) > PodHTTPMaxPods {
		return nil, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("%s %s has %d running pods; at most %d per run", target.Kind, target.Name, len(names), PodHTTPMaxPods)}
	}
	return names, nil
}
func PodProxyRefused(status uint16, body []byte) bool {
	if status != 403 && status != 405 {
		return false
	}
	if len(body) > 4096 {
		body = body[:4096]
	}
	text := lossyUTF8(body)
	return strings.Contains(text, `"kind":"Status"`) && strings.Contains(text, "proxy")
}
func PodProxyFailedBeforeSend(err string) bool {
	for _, marker := range []string{"kubectl proxy socket:", "kubectl proxy handshake:", "proxy request:"} {
		if strings.Contains(err, marker) {
			return true
		}
	}
	return false
}
