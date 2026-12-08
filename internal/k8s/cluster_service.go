package k8s

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"otto/internal/auth"
	"otto/internal/chronotime"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/secrets"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"time"
)

type ClusterServiceOptions struct {
	Store            *state.Store
	Secrets          secrets.SecretStore
	Events           *events.Bus
	DataDir          string
	Executor         Executor
	Locator          ToolLocator
	LookupEnv        func(string) (string, bool)
	Home             *string
	Spawner          Spawner
	ProjectDiscovery DiscoveryProjector
	// Real optional runtime owners supply these once present. Nil means the
	// optional monitoring engine / pod-HTTP pool is absent, never fake success.
	PurgeMonitor  func(context.Context, string) error
	ForgetPodHTTP func(context.Context, string)
}
type ClusterService struct {
	store            *state.Store
	repo             *ClustersRepo
	security         *Access
	secrets          secrets.SecretStore
	events           *events.Bus
	dataDir          string
	executor         Executor
	locator          ToolLocator
	lookup           func(string) (string, bool)
	tokens           *TokenCache
	installer        *Installer
	purgeMonitor     func(context.Context, string) error
	forgetPodHTTP    func(context.Context, string)
	spawner          Spawner
	projectDiscovery DiscoveryProjector
}

func NewClusterService(o ClusterServiceOptions) (*ClusterService, error) {
	if o.Store == nil || o.Secrets == nil || o.Events == nil || o.DataDir == "" {
		return nil, errors.New("Kubernetes cluster service requires store, secrets, shared events and owned data directory")
	}
	if o.Executor == nil {
		o.Executor = OSExecutor{}
	}
	tokens, e := NewTokenCache(TokenOptions{DataDir: o.DataDir, Executor: o.Executor, LookupEnv: o.LookupEnv, Home: o.Home})
	if e != nil {
		return nil, e
	}
	installer, e := NewInstaller(InstallerOptions{Executor: o.Executor, Events: o.Events, Locator: o.Locator})
	if e != nil {
		tokens.Close()
		return nil, e
	}
	lookup := o.LookupEnv
	if lookup == nil {
		lookup = os.LookupEnv
	}
	return &ClusterService{store: o.Store, repo: NewClustersRepo(o.Store), security: NewAccess(o.Store), secrets: o.Secrets, events: o.Events, dataDir: o.DataDir, executor: o.Executor, locator: o.Locator, lookup: lookup, tokens: tokens, installer: installer, purgeMonitor: o.PurgeMonitor, forgetPodHTTP: o.ForgetPodHTTP, spawner: o.Spawner, projectDiscovery: o.ProjectDiscovery}, nil
}
func (s *ClusterService) Close()                                      { s.installer.Close(); s.tokens.Close() }
func (s *ClusterService) Repo() *ClustersRepo                         { return s.repo }
func (s *ClusterService) Installer() *Installer                       { return s.installer }
func (s *ClusterService) DataDir() string                             { return s.dataDir }
func (s *ClusterService) List(ctx context.Context) ([]Cluster, error) { return s.repo.List(ctx) }
func (s *ClusterService) Get(ctx context.Context, id string) (Cluster, error) {
	return s.repo.Get(ctx, id)
}
func (s *ClusterService) broadcast(id string, deleted bool) {
	_, _ = s.events.Publish(events.K8sClusterUpdated{ClusterID: id, Deleted: deleted})
}
func (s *ClusterService) program() string {
	if p := s.locator.Locate(KubectlTool, s.dataDir); p != nil {
		return *p
	}
	return "kubectl"
}
func (s *ClusterService) KubectlFor(ctx context.Context, cluster Cluster) (*Kubectl, error) {
	if path := s.tokens.Cached(cluster); path != nil {
		selected := cluster
		selected.KubeconfigPath = path
		k := NewKubectl(s.program(), selected, nil)
		k.Executor = s.executor
		k.Reauth = func(ctx context.Context) (*Kubectl, error) {
			s.tokens.Forget(cluster.ID)
			return s.kubectlFresh(ctx, cluster)
		}
		return k, nil
	}
	return s.kubectlFresh(ctx, cluster)
}
func (s *ClusterService) AWSEnvFor(ctx context.Context, cluster Cluster) ([][2]string, error) {
	return AWSEnvFor(ctx, s.store, s.secrets, cluster)
}
func (s *ClusterService) kubectlFresh(ctx context.Context, cluster Cluster) (*Kubectl, error) {
	env, e := s.AWSEnvFor(ctx, cluster)
	if e != nil {
		return nil, e
	}
	overlay, e := s.tokens.OverlayFor(ctx, s.program(), cluster, env)
	if e != nil {
		return nil, e
	}
	selected := cluster
	if overlay != nil {
		selected.KubeconfigPath = overlay
	}
	k := NewKubectl(s.program(), selected, env)
	k.Executor = s.executor
	return k, nil
}
func (s *ClusterService) Create(ctx context.Context, user identity.User, req UpsertClusterRequest) (Cluster, error) {
	if e := RequireSetupAuthority(ctx, user); e != nil {
		return Cluster{}, e
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return Cluster{}, core.Error{Kind: core.Invalid, Detail: "name is required"}
	}
	if source := cleanOptional(req.Source); source != nil && *source != "kubeconfig" {
		return Cluster{}, core.Error{Kind: core.Invalid, Detail: "source must be 'kubeconfig' here — use /k8s/clusters/import for pasted YAML or the AWS module for EKS"}
	}
	contextName := strings.TrimSpace(req.ContextName)
	if contextName == "" {
		return Cluster{}, core.Error{Kind: core.Invalid, Detail: "context_name is required"}
	}
	var path *string
	if raw := cleanOptional(req.KubeconfigPath); raw != nil {
		expanded, e := ValidatedKubeconfigPath(*raw, s.dataDir, s.lookup)
		if e != nil {
			return Cluster{}, e
		}
		if e = CheckKubeconfigFile(expanded, &contextName); e != nil {
			return Cluster{}, e
		}
		path = &expanded
	}
	params := map[string]any{}
	if req.KnownNamespaces != nil {
		params["known_namespaces"] = NormaliseNamespaces(*req.KnownNamespaces)
	}
	environment := connectionsrepo.Dev
	if req.Environment != nil {
		environment = *req.Environment
	}
	creator := user.ID
	cluster, e := s.repo.Create(ctx, NewCluster{ID: core.NewID(), Name: name, Source: Kubeconfig, KubeconfigPath: path, ContextName: contextName, DefaultNamespace: CleanNamespace(req.DefaultNamespace), Environment: environment, Color: cleanOptional(req.Color), Params: json.RawMessage(actionJSON(params)), CreatedBy: &creator})
	if e != nil {
		return Cluster{}, e
	}
	if e = s.security.Initialize(ctx, user, cluster.ID); e != nil {
		return Cluster{}, e
	}
	s.broadcast(cluster.ID, false)
	return cluster, nil
}
func writeClusterPrivate(path string, body []byte) error {
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if e != nil {
		return core.Error{Kind: core.Internal, Detail: fmt.Sprintf("write %s: %v", path, e)}
	}
	defer f.Close()
	if _, e = f.Write(body); e != nil {
		return core.Error{Kind: core.Internal, Detail: fmt.Sprintf("write %s: %v", path, e)}
	}
	_ = os.Chmod(path, 0600)
	return nil
}
func (s *ClusterService) writeKubeconfig(id, yaml string) (string, error) {
	dir := filepath.Join(s.dataDir, "kube")
	if e := os.MkdirAll(dir, 0777); e != nil {
		return "", core.Error{Kind: core.Internal, Detail: fmt.Sprintf("create %s: %v", dir, e)}
	}
	_ = os.Chmod(dir, 0700)
	path := filepath.Join(dir, id+".yaml")
	return path, writeClusterPrivate(path, []byte(yaml))
}
func (s *ClusterService) raw(ctx context.Context, inv Invocation, checked bool) (CLIOutput, error) {
	out, e := s.executor.Execute(ctx, inv)
	if e == nil && checked && out.Status != 0 {
		e = ClassifyFailure(inv.Program, out.Stderr)
	}
	return out, e
}
func (s *ClusterService) Import(ctx context.Context, user identity.User, req ImportClusterRequest) (Cluster, error) {
	if e := RequireSetupAuthority(ctx, user); e != nil {
		return Cluster{}, e
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return Cluster{}, core.Error{Kind: core.Invalid, Detail: "name is required"}
	}
	yaml := strings.TrimSpace(req.KubeconfigYAML)
	if yaml == "" {
		return Cluster{}, core.Error{Kind: core.Invalid, Detail: "kubeconfig_yaml is required"}
	}
	if len(yaml) > ImportMaxBytes {
		return Cluster{}, core.Error{Kind: core.PayloadTooLarge, Detail: "kubeconfig_yaml exceeds 1 MiB"}
	}
	if e := CheckKubeconfigYAML(yaml, nil); e != nil {
		return Cluster{}, e
	}
	id := core.NewID()
	path, e := s.writeKubeconfig(id, yaml)
	if e != nil {
		return Cluster{}, e
	}
	out, e := s.raw(ctx, Invocation{Program: s.program(), Args: []string{"--kubeconfig", path, "config", "view", "-o", "json"}, Timeout: 15 * time.Second}, true)
	var view any
	if e == nil {
		view, e = ParseJSON(out.Stdout)
	}
	if e != nil {
		_ = os.Remove(path)
		var d core.Error
		if errors.As(e, &d) && d.Kind == core.Invalid && strings.Contains(d.Detail, "not installed") {
			return Cluster{}, d
		}
		return Cluster{}, core.Error{Kind: core.Invalid, Detail: "kubeconfig did not validate: " + e.Error()}
	}
	contexts := ParseConfigView(view, path)
	if len(contexts) == 0 {
		_ = os.Remove(path)
		return Cluster{}, core.Error{Kind: core.Invalid, Detail: "kubeconfig has no contexts"}
	}
	contextName := cleanOptional(req.ContextName)
	if contextName != nil {
		found := false
		names := []string{}
		for _, c := range contexts {
			names = append(names, c.Name)
			if c.Name == *contextName {
				found = true
			}
		}
		if !found {
			_ = os.Remove(path)
			return Cluster{}, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("context '%s' not found in the pasted kubeconfig (has: %s)", *contextName, strings.Join(names, ", "))}
		}
	} else {
		chosen := contexts[0].Name
		for _, c := range contexts {
			if c.Current {
				chosen = c.Name
				break
			}
		}
		contextName = &chosen
	}
	namespace := CleanNamespace(req.DefaultNamespace)
	if namespace == nil {
		for _, c := range contexts {
			if c.Name == *contextName {
				namespace = c.Namespace
				break
			}
		}
	}
	environment := connectionsrepo.Dev
	if req.Environment != nil {
		environment = *req.Environment
	}
	creator := user.ID
	cluster, e := s.repo.Create(ctx, NewCluster{ID: id, Name: name, Source: Imported, KubeconfigPath: &path, ContextName: *contextName, DefaultNamespace: namespace, Environment: environment, Color: cleanOptional(req.Color), Params: json.RawMessage(`{}`), CreatedBy: &creator})
	if e != nil {
		_ = os.Remove(path)
		return Cluster{}, e
	}
	if e = s.security.Initialize(ctx, user, id); e != nil {
		return Cluster{}, e
	}
	s.broadcast(id, false)
	return cluster, nil
}
func (s *ClusterService) Update(ctx context.Context, id string, user identity.User, req PatchClusterRequest) (Cluster, error) {
	if e := s.security.Check(ctx, user, id, "configure", nil); e != nil {
		return Cluster{}, e
	}
	current, e := s.repo.Get(ctx, id)
	if e != nil {
		return Cluster{}, e
	}
	equal := func(a, b *string) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }
	if !auth.RootAuthority(ctx, user) {
		pathChanged := false
		if req.KubeconfigPath != nil {
			var normalized *string
			if p := strings.TrimSpace(*req.KubeconfigPath); p != "" {
				value := ExpandKubeconfigTilde(p, s.lookup)
				normalized = &value
			}
			pathChanged = !equal(normalized, current.KubeconfigPath)
		}
		if pathChanged || req.ContextName != nil && strings.TrimSpace(*req.ContextName) != current.ContextName || req.DefaultNamespace != nil && !equal(CleanNamespace(req.DefaultNamespace), current.DefaultNamespace) || req.Environment != nil && *req.Environment != current.Environment {
			return Cluster{}, core.Error{Kind: core.Forbidden, Detail: "only root can change Kubernetes identity or execution configuration"}
		}
		req.KubeconfigPath = nil
		req.ContextName = nil
		req.DefaultNamespace = nil
		req.Environment = nil
	}
	var pathPatch **string
	if req.KubeconfigPath != nil {
		if current.Source.OttoOwnedKubeconfig() {
			return Cluster{}, core.Error{Kind: core.Invalid, Detail: "kubeconfig_path of an imported/EKS cluster is managed by Otto"}
		}
		var path *string
		if raw := cleanOptional(req.KubeconfigPath); raw != nil {
			expanded, e := ValidatedKubeconfigPath(*raw, s.dataDir, s.lookup)
			if e != nil {
				return Cluster{}, e
			}
			path = &expanded
		}
		pathPatch = &path
	}
	if req.Name != nil && strings.TrimSpace(*req.Name) == "" {
		return Cluster{}, core.Error{Kind: core.Invalid, Detail: "name cannot be empty"}
	}
	if req.ContextName != nil && strings.TrimSpace(*req.ContextName) == "" {
		return Cluster{}, core.Error{Kind: core.Invalid, Detail: "context_name cannot be empty"}
	}
	if pathPatch != nil || req.ContextName != nil {
		path := current.KubeconfigPath
		if pathPatch != nil {
			path = *pathPatch
		}
		contextName := current.ContextName
		if req.ContextName != nil {
			contextName = strings.TrimSpace(*req.ContextName)
		}
		if path != nil {
			if e = CheckKubeconfigFile(*path, &contextName); e != nil {
				return Cluster{}, e
			}
		}
	}
	patch := ClusterPatch{Name: req.Name, KubeconfigPath: pathPatch, Environment: req.Environment}
	if req.ContextName != nil {
		v := strings.TrimSpace(*req.ContextName)
		patch.ContextName = &v
	}
	if req.DefaultNamespace != nil {
		v := CleanNamespace(req.DefaultNamespace)
		patch.DefaultNamespace = &v
	}
	if req.Color != nil {
		v := cleanOptional(req.Color)
		patch.Color = &v
	}
	if req.KnownNamespaces != nil {
		v := NormaliseNamespaces(*req.KnownNamespaces)
		patch.KnownNamespaces = &v
	}
	cluster, e := s.repo.Update(ctx, id, patch)
	if e != nil {
		return Cluster{}, e
	}
	s.broadcast(id, false)
	return cluster, nil
}

// Delete is called after the HTTP/MCP configure check. Optional runtime hooks
// must be supplied by actual monitor/pod-HTTP owners when those engines exist.
func (s *ClusterService) Delete(ctx context.Context, id string) error {
	cluster, e := s.repo.Delete(ctx, id)
	if e != nil {
		return e
	}
	if s.purgeMonitor != nil {
		if e = s.purgeMonitor(ctx, id); e != nil {
			slog.Debug("k8s monitor purge on delete", "error", e)
		}
	}
	if cluster.Source.OttoOwnedKubeconfig() && cluster.KubeconfigPath != nil {
		path := *cluster.KubeconfigPath
		if k8sPathStartsWith(path, filepath.Join(s.dataDir, "kube")) {
			if e = os.Remove(path); e != nil && !os.IsNotExist(e) {
				slog.Warn("k8s: could not remove kubeconfig", "path", path, "error", e)
			}
		}
	}
	s.tokens.Forget(id)
	if s.forgetPodHTTP != nil {
		s.forgetPodHTTP(ctx, id)
	}
	s.broadcast(id, true)
	return nil
}
func (s *ClusterService) Test(ctx context.Context, cluster Cluster) (ClusterTestResponse, error) {
	k, e := s.KubectlFor(ctx, cluster)
	if e != nil {
		return ClusterTestResponse{}, e
	}
	args := k.ArgvStream("version", "-o", "json", "--request-timeout=8s")
	filtered := args[:0]
	for _, a := range args {
		if a != "--request-timeout" {
			filtered = append(filtered, a)
		}
	}
	out, e := s.raw(ctx, Invocation{Program: k.Program, Args: filtered, Env: k.Env, Timeout: 15 * time.Second}, false)
	if e != nil {
		return ClusterTestResponse{}, e
	}
	parsed, _ := ParseJSON(out.Stdout)
	version := stringAt(parsed, "/serverVersion/gitVersion")
	ok := out.Status == 0 && version != nil
	message := ""
	if ok {
		message = fmt.Sprintf("connected to %s (%s)", cluster.ContextName, *version)
		_ = s.repo.Touch(ctx, cluster.ID)
	} else {
		failure := ClassifyFailure(k.Program, out.Stderr)
		var d core.Error
		if errors.As(failure, &d) && d.Kind == core.Invalid && strings.TrimSpace(out.Stderr) == "" {
			message = d.Detail
		} else {
			message = failure.Error()
		}
	}
	return ClusterTestResponse{OK: ok, LatencyMS: out.DurationMS, Message: message, ServerVersion: version}, nil
}
func (s *ClusterService) Capabilities(ctx context.Context, cluster Cluster, refresh bool) (Capabilities, error) {
	if !refresh && len(cluster.Capabilities) > 0 {
		if cached, ok := parseCapabilities(cluster.Capabilities); ok {
			return cached, nil
		}
	}
	k, e := s.KubectlFor(ctx, cluster)
	if e != nil {
		return Capabilities{}, e
	}
	caps, e := ProbeCapabilities(ctx, k)
	if e != nil {
		return Capabilities{}, e
	}
	raw, e := json.Marshal(caps)
	if e != nil {
		raw = json.RawMessage(`null`)
	}
	if e = s.repo.SetCapabilities(ctx, cluster.ID, raw); e != nil {
		return Capabilities{}, e
	}
	return caps, nil
}
func (s *ClusterService) CachedCapabilities(ctx context.Context, cluster Cluster) Capabilities {
	caps, e := s.Capabilities(ctx, cluster, false)
	if e == nil {
		return caps
	}
	return Capabilities{CheckedAt: chronotime.Now()}
}
func (s *ClusterService) DiscoveryFiles() []string {
	files := []string{}
	if s.tokens.home != nil {
		files = append(files, filepath.Join(*s.tokens.home, ".kube", "config"))
	}
	if value, ok := s.lookup("KUBECONFIG"); ok {
		for _, p := range strings.Split(value, string(os.PathListSeparator)) {
			if p != "" {
				files = append(files, ExpandKubeconfigTilde(p, s.lookup))
			}
		}
	}
	seen := map[string]bool{}
	out := []string{}
	for _, p := range files {
		if info, e := os.Stat(p); e == nil && info.Mode().IsRegular() {
			key := strings.Join(k8sPathComponents(p), "\x00")
			if !seen[key] {
				seen[key] = true
				out = append(out, p)
			}
		}
	}
	return out
}
func (s *ClusterService) Discover(ctx context.Context) ([]DiscoveredContext, error) {
	out := []DiscoveredContext{}
	for _, path := range s.DiscoveryFiles() {
		res, e := s.raw(ctx, Invocation{Program: s.program(), Args: []string{"--kubeconfig", path, "config", "view", "-o", "json"}, Timeout: 15 * time.Second}, true)
		if e == nil {
			if value, e := ParseJSON(res.Stdout); e == nil {
				if s.projectDiscovery != nil {
					if rows, ok := projectConfigView(ctx, value, path, s.projectDiscovery); ok {
						out = append(out, rows...)
						continue
					}
				}
				out = append(out, ParseConfigView(value, path)...)
			}
			continue
		}
		var d core.Error
		if errors.As(e, &d) && d.Kind == core.Invalid && strings.Contains(d.Detail, "not installed") {
			return nil, d
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		slog.Warn("k8s discover", "path", path, "error", e)
	}
	return out, nil
}
