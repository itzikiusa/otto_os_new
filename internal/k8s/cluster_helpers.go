package k8s

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"otto/internal/awsenv"
	"otto/internal/chronotime"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/secrets"
	"otto/internal/state"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

const ImportMaxBytes = 1024 * 1024
const KubeconfigMaxBytes int64 = 4 * ImportMaxBytes

type UpsertClusterRequest struct {
	Name             string                       `json:"name"`
	Source           *string                      `json:"source"`
	KubeconfigPath   *string                      `json:"kubeconfig_path"`
	ContextName      string                       `json:"context_name"`
	DefaultNamespace *string                      `json:"default_namespace"`
	Environment      *connectionsrepo.Environment `json:"environment"`
	Color            *string                      `json:"color"`
	KnownNamespaces  *[]string                    `json:"known_namespaces"`
}
type PatchClusterRequest struct {
	Name             *string                      `json:"name"`
	KubeconfigPath   *string                      `json:"kubeconfig_path"`
	ContextName      *string                      `json:"context_name"`
	DefaultNamespace *string                      `json:"default_namespace"`
	Environment      *connectionsrepo.Environment `json:"environment"`
	Color            *string                      `json:"color"`
	KnownNamespaces  *[]string                    `json:"known_namespaces"`
}
type ImportClusterRequest struct {
	Name             string                       `json:"name"`
	KubeconfigYAML   string                       `json:"kubeconfig_yaml"`
	ContextName      *string                      `json:"context_name"`
	DefaultNamespace *string                      `json:"default_namespace"`
	Environment      *connectionsrepo.Environment `json:"environment"`
	Color            *string                      `json:"color"`
}
type DiscoveredContext struct {
	Name           string  `json:"name"`
	Cluster        string  `json:"cluster"`
	User           string  `json:"user"`
	Namespace      *string `json:"namespace,omitempty"`
	KubeconfigPath string  `json:"kubeconfig_path"`
	Server         *string `json:"server,omitempty"`
	Current        bool    `json:"current"`
}
type ClusterTestResponse struct {
	OK            bool    `json:"ok"`
	LatencyMS     uint64  `json:"latency_ms"`
	Message       string  `json:"message"`
	ServerVersion *string `json:"server_version,omitempty"`
}
type Capabilities struct {
	ServerVersion *string         `json:"server_version,omitempty"`
	MetricsServer bool            `json:"metrics_server"`
	ArgoRollouts  bool            `json:"argo_rollouts"`
	ArgoCD        bool            `json:"argocd"`
	CheckedAt     chronotime.Time `json:"checked_at"`
}

func NormaliseNamespaces(list []string) []string {
	out := make([]string, 0, len(list))
	for _, n := range list {
		if n = asciiLower(strings.TrimSpace(n)); n != "" {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	if len(out) == 0 {
		return out
	}
	write := 1
	for _, s := range out[1:] {
		if s != out[write-1] {
			out[write] = s
			write++
		}
	}
	return out[:write]
}
func cleanOptional(s *string) *string {
	if s == nil {
		return nil
	}
	value := strings.TrimSpace(*s)
	if value == "" {
		return nil
	}
	return &value
}
func CleanNamespace(s *string) *string {
	v := cleanOptional(s)
	if v != nil {
		lower := asciiLower(*v)
		return &lower
	}
	return nil
}
func ParseConfigView(v any, kubeconfigPath string) []DiscoveredContext {
	current := strAt(v, "/current-context")
	servers := map[string]string{}
	for _, c := range arrAt(v, "/clusters") {
		name, server := stringAt(c, "/name"), stringAt(c, "/cluster/server")
		if name != nil && server != nil {
			servers[*name] = *server
		}
	}
	out := []DiscoveredContext{}
	for _, c := range arrAt(v, "/contexts") {
		name := stringAt(c, "/name")
		if name == nil {
			continue
		}
		cluster := strAt(c, "/context/cluster")
		var server *string
		if value, ok := servers[cluster]; ok {
			server = &value
		}
		out = append(out, DiscoveredContext{Name: *name, Cluster: cluster, User: strAt(c, "/context/user"), Namespace: stringAt(c, "/context/namespace"), KubeconfigPath: kubeconfigPath, Server: server, Current: *name == current})
	}
	return out
}
func ParseArgoResources(stdout string) (rollouts, applications bool) {
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		if line == "rollouts.argoproj.io" || strings.HasPrefix(line, "rollouts.") {
			rollouts = true
		}
		if line == "applications.argoproj.io" || strings.HasPrefix(line, "applications.") {
			applications = true
		}
	}
	return
}
func ExpandKubeconfigTilde(path string, lookup func(string) (string, bool)) string {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	home := func() (string, bool) {
		if h, ok := lookup("HOME"); ok && utf8.ValidString(h) {
			return h, true
		}
		h, ok := lookup("USERPROFILE")
		return h, ok && utf8.ValidString(h)
	}
	if path == "~" {
		if h, ok := home(); ok {
			return h
		}
	}
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		if h, ok := home(); ok {
			return strings.TrimRight(h, "/") + "/" + rest
		}
	}
	return path
}
func canonicalExisting(path string) (string, error) {
	if path == "" {
		return "", &os.PathError{Op: "canonicalize", Path: path, Err: os.ErrNotExist}
	}
	p, e := filepath.EvalSymlinks(path)
	if e != nil {
		return "", e
	}
	return filepath.Abs(p)
}
func readableKubeconfig(path string) (string, error) {
	canonical, e := canonicalExisting(path)
	if e != nil {
		return "", core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("kubeconfig file not found: %s (%v)", path, e)}
	}
	info, e := os.Stat(canonical)
	if e != nil {
		return "", core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("kubeconfig %s: %v", path, e)}
	}
	if !info.Mode().IsRegular() {
		return "", core.Error{Kind: core.Invalid, Detail: "kubeconfig " + path + " is not a regular file"}
	}
	if info.Size() > KubeconfigMaxBytes {
		return "", core.Error{Kind: core.Invalid, Detail: "kubeconfig " + path + " is too large to check"}
	}
	return canonical, nil
}
func k8sPathComponents(path string) []string {
	out := []string{}
	if strings.HasPrefix(path, "/") {
		out = append(out, "/")
	}
	for i, part := range strings.Split(path, "/") {
		if part == "" || part == "." && !(i == 0 && !strings.HasPrefix(path, "/")) {
			continue
		}
		out = append(out, part)
	}
	return out
}
func k8sPathStartsWith(path, root string) bool {
	p, r := k8sPathComponents(path), k8sPathComponents(root)
	if len(r) > len(p) {
		return false
	}
	for i := range r {
		if p[i] != r[i] {
			return false
		}
	}
	return true
}
func ValidatedKubeconfigPath(raw, dataDir string, lookup func(string) (string, bool)) (string, error) {
	expanded := ExpandKubeconfigTilde(strings.TrimSpace(raw), lookup)
	canonical, e := readableKubeconfig(expanded)
	if e != nil {
		return "", e
	}
	data, e := canonicalExisting(dataDir)
	if e != nil {
		data = dataDir
	}
	if k8sPathStartsWith(canonical, data) {
		return "", core.Error{Kind: core.Invalid, Detail: "kubeconfig " + raw + " is inside Otto's data directory; use /k8s/clusters/import for a pasted kubeconfig"}
	}
	return expanded, nil
}
func CheckKubeconfigFile(path string, contextName *string) error {
	canonical, e := readableKubeconfig(path)
	if e != nil {
		return e
	}
	raw, e := os.ReadFile(canonical)
	if e != nil {
		return core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("kubeconfig %s: %v", path, e)}
	}
	if !utf8.Valid(raw) {
		return core.Error{Kind: core.Invalid, Detail: "kubeconfig " + path + ": stream did not contain valid UTF-8"}
	}
	return CheckKubeconfigYAML(string(raw), contextName)
}
func AWSEnvFromRow(authMode string, profile *string, region string, params any, secretJSON *string) [][2]string {
	endpoint := stringAt(params, "/endpoint_url")
	auth := awsenv.Auth{Mode: awsenv.Profile, Profile: profile}
	if authMode != "profile" {
		auth = awsenv.Auth{Mode: awsenv.AccessKeys}
		var secret any
		if secretJSON != nil {
			secret, _ = ParseJSON(*secretJSON)
		}
		keyID, secretKey := stringAt(params, "/access_key_id"), stringAt(secret, "/secret_access_key")
		if keyID != nil && *keyID != "" && secretKey != nil {
			auth.Credentials = &awsenv.StaticCreds{AccessKeyID: *keyID, SecretAccessKey: *secretKey, SessionToken: stringAt(secret, "/session_token")}
		}
	}
	return awsenv.Build(auth, region, endpoint)
}
func AWSEnvFor(ctx context.Context, store *state.Store, secretStore secrets.SecretStore, cluster Cluster) ([][2]string, error) {
	if cluster.Source != EKS || cluster.AWSAccountID == nil {
		return [][2]string{}, nil
	}
	var authMode, region, paramsJSON string
	var profile, secretRef sql.NullString
	e := store.Reader.QueryRowContext(ctx, `SELECT auth_mode, profile, region, params_json, secret_ref FROM aws_accounts WHERE id = ?`, *cluster.AWSAccountID).Scan(&authMode, &profile, &region, &paramsJSON, &secretRef)
	if errors.Is(e, sql.ErrNoRows) {
		return [][2]string{}, nil
	}
	if e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "aws account lookup: " + e.Error()}
	}
	params, _ := ParseJSON(paramsJSON)
	var secret *string
	if secretRef.Valid {
		if secretStore == nil {
			return nil, core.Error{Kind: core.Internal, Detail: "Kubernetes secret store not configured"}
		}
		value, ok, e := secretStore.Get(secretRef.String)
		if e != nil {
			return nil, e
		}
		if ok {
			secret = &value
		}
	}
	var profilePtr *string
	if profile.Valid {
		profilePtr = &profile.String
	}
	return AWSEnvFromRow(authMode, profilePtr, region, params, secret), nil
}
