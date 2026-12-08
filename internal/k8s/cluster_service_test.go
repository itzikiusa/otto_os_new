package k8s

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/chronotime"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
	"path/filepath"
	"strings"
	"testing"
)

func clusterServiceFixture(t *testing.T, executor Executor) (*ClusterService, identity.User, *events.Bus) {
	t.Helper()
	store := clusterStore(t)
	root, e := identity.New(store).Create(context.Background(), "cluster-root", "hash", "Root", true)
	if e != nil {
		t.Fatal(e)
	}
	bus, e := events.NewBus(64)
	if e != nil {
		t.Fatal(e)
	}
	home := t.TempDir()
	service, e := NewClusterService(ClusterServiceOptions{Store: store, Secrets: &clusterSecrets{}, Events: bus, DataDir: t.TempDir(), Executor: executor, LookupEnv: func(k string) (string, bool) {
		if k == "HOME" {
			return home, true
		}
		return "", false
	}, Home: &home, Locator: ToolLocator{Path: ptr(""), Home: &home, SystemBins: []string{}}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { service.Close(); bus.Close() })
	return service, root, bus
}
func TestClusterServiceCreateUpdateIdentityAndPartialACLCommit(t *testing.T) {
	ctx := context.Background()
	service, root, bus := clusterServiceFixture(t, executorFunc(func(context.Context, Invocation) (CLIOutput, error) {
		t.Fatal("metadata operation launched kubectl")
		return CLIOutput{}, nil
	}))
	rx := bus.Subscribe()
	defer rx.Close()
	known := []string{" Shop ", "shop", "PAYMENTS"}
	cluster, e := service.Create(ctx, root, UpsertClusterRequest{Name: " named ", ContextName: " ctx ", DefaultNamespace: ptr(" Shop "), KnownNamespaces: &known})
	if e != nil || cluster.Name != "named" || cluster.ContextName != "ctx" || cluster.DefaultNamespace == nil || *cluster.DefaultNamespace != "shop" || cluster.Environment != connectionsrepo.Dev || strings.Join(cluster.KnownNamespaces, ",") != "payments,shop" || cluster.CreatedBy == nil || *cluster.CreatedBy != root.ID {
		t.Fatal(cluster, e)
	}
	event, e := rx.TryRecv()
	if e != nil {
		t.Fatal(e)
	}
	if v, ok := event.(events.K8sClusterUpdated); !ok || v.ClusterID != cluster.ID || v.Deleted {
		t.Fatal(event)
	}
	withheld := auth.WithRequestCredential(ctx, auth.RequestCredential{Agent: true, RootWithheld: true})
	_, e = service.Create(withheld, root, UpsertClusterRequest{Name: "x", ContextName: "ctx"})
	errorKind(t, e, core.Forbidden)
	updated, e := service.Update(ctx, cluster.ID, root, PatchClusterRequest{Name: ptr("new"), DefaultNamespace: ptr(" PAYMENTS ")})
	if e != nil || updated.Name != "new" || updated.DefaultNamespace == nil || *updated.DefaultNamespace != "payments" {
		t.Fatal(updated, e)
	}
	_, e = service.Update(withheld, cluster.ID, root, PatchClusterRequest{ContextName: ptr("other")})
	errorKind(t, e, core.Forbidden)
	if _, e = service.Update(withheld, cluster.ID, root, PatchClusterRequest{Name: ptr("agent-visible")}); e != nil {
		t.Fatal(e)
	}
	user, e := identity.New(service.store).Create(ctx, "cluster-user", "hash", "User", false)
	if e != nil {
		t.Fatal(e)
	}
	if e = access.NewGrantsRepo(service.store).SetGrants(ctx, user.ID, []access.Grant{{Feature: access.Kubernetes, Capability: access.Admin}}); e != nil {
		t.Fatal(e)
	}
	repo := access.NewResourceAccessRepo(service.store)
	policy, e := repo.GetPolicy(ctx, access.K8sCluster, cluster.ID)
	if e != nil {
		t.Fatal(e)
	}
	policy.Rules = append(policy.Rules, access.AccessRule{ID: core.NewID(), SubjectKind: access.SubjectUser, SubjectID: user.ID, Effect: access.Allow, Operations: []string{"discover", "configure"}})
	if _, e = repo.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: root.ID}); e != nil {
		t.Fatal(e)
	}
	if _, e = service.Update(ctx, cluster.ID, user, PatchClusterRequest{ContextName: ptr(" ctx "), DefaultNamespace: ptr(" PAYMENTS "), Environment: optional(connectionsrepo.Dev), Name: ptr("human-metadata")}); e != nil {
		t.Fatal("same execution form should be stripped", e)
	}
	_, e = service.Update(ctx, cluster.ID, user, PatchClusterRequest{Environment: optional(connectionsrepo.Prod)})
	errorKind(t, e, core.Forbidden)
	// Source commits the cluster row before ACL initialization; failure leaves it.
	// Migration 0119 seeds an empty policy during cluster INSERT. The later
	// initializer updates that policy, so inject at UPDATE, not the seed INSERT.
	if _, e = service.store.Writer.ExecContext(ctx, `CREATE TRIGGER fail_cluster_acl BEFORE UPDATE ON resource_access_policies BEGIN SELECT RAISE(FAIL,'injected ACL failure'); END`); e != nil {
		t.Fatal(e)
	}
	_, e = service.Create(ctx, root, UpsertClusterRequest{Name: "left-after-acl-error", ContextName: "ctx"})
	errorKind(t, e, core.Internal)
	list, e := service.List(ctx)
	if e != nil || len(list) != 2 {
		t.Fatal(list, e)
	}
}
func TestClusterServiceImportValidateOwnedFilesAndDelete(t *testing.T) {
	ctx := context.Background()
	view := fixtureJSON(t, "config_view")
	calls := 0
	service, root, _ := clusterServiceFixture(t, executorFunc(func(_ context.Context, inv Invocation) (CLIOutput, error) {
		calls++
		if inv.Program != "kubectl" || len(inv.Args) != 6 || inv.Args[0] != "--kubeconfig" || strings.Join(inv.Args[2:], " ") != "config view -o json" {
			t.Fatal(inv)
		}
		return CLIOutput{Stdout: actionJSON(view)}, nil
	}))
	yaml := "apiVersion: v1\nkind: Config\n"
	cluster, e := service.Import(ctx, root, ImportClusterRequest{Name: "imported", KubeconfigYAML: yaml, ContextName: ptr("prod")})
	if e != nil || cluster.Source != Imported || cluster.ContextName != "prod" || cluster.DefaultNamespace == nil || *cluster.DefaultNamespace != "shop" || calls != 1 {
		t.Fatal(cluster, e, calls)
	}
	path := *cluster.KubeconfigPath
	raw, e := os.ReadFile(path)
	if e != nil || string(raw) != strings.TrimSpace(yaml) {
		t.Fatal(string(raw), e)
	}
	info, e := os.Stat(path)
	if e != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, e)
	}
	_, e = service.Update(ctx, cluster.ID, root, PatchClusterRequest{KubeconfigPath: &path})
	errorKind(t, e, core.Invalid)
	if e = writeTokenPrivate(TokenOverlayPath(service.dataDir, cluster.ID), []byte(`{}`)); e != nil {
		t.Fatal(e)
	}
	if e = service.Delete(ctx, cluster.ID); e != nil {
		t.Fatal(e)
	}
	for _, p := range []string{path, TokenOverlayPath(service.dataDir, cluster.ID)} {
		if _, e = os.Stat(p); !os.IsNotExist(e) {
			t.Fatal(p, e)
		}
	}
	_, e = service.Import(ctx, root, ImportClusterRequest{Name: "bad context", KubeconfigYAML: yaml, ContextName: ptr("missing")})
	errorKind(t, e, core.Invalid)
	entries, e := os.ReadDir(filepath.Join(service.dataDir, "kube"))
	if e != nil {
		t.Fatal(e)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".yaml") {
			t.Fatal("failed import retained yaml", entry.Name())
		}
	}
	before := calls
	_, e = service.Import(ctx, root, ImportClusterRequest{Name: "bad plugin", KubeconfigYAML: "users:\n- name: u\n  user:\n    exec: {command: sh, args: [-c, bad]}"})
	errorKind(t, e, core.Invalid)
	if calls != before {
		t.Fatal("refused pasted plugin reached kubectl")
	}
	// User source paths survive deletion even when the row was inserted directly.
	userPath := filepath.Join(t.TempDir(), "config")
	if e = os.WriteFile(userPath, []byte("user fixture"), 0600); e != nil {
		t.Fatal(e)
	}
	c := newCluster("user-config", Kubeconfig)
	c.KubeconfigPath = &userPath
	if _, e = service.repo.Create(ctx, c); e != nil {
		t.Fatal(e)
	}
	if e = service.Delete(ctx, c.ID); e != nil {
		t.Fatal(e)
	}
	if raw, e = os.ReadFile(userPath); e != nil || string(raw) != "user fixture" {
		t.Fatal(string(raw), e)
	}
}
func TestClusterServiceKubectlCacheCapabilityAndTestUseActualAdapters(t *testing.T) {
	ctx := context.Background()
	calls := []Invocation{}
	service, root, _ := clusterServiceFixture(t, executorFunc(func(_ context.Context, inv Invocation) (CLIOutput, error) {
		calls = append(calls, inv)
		joined := strings.Join(inv.Args, " ")
		if strings.Contains(joined, "config view") {
			return CLIOutput{Stdout: `{"users":[{"user":{"token":"static-fixture"}}]}`}, nil
		}
		return CLIOutput{Stdout: `{"serverVersion":{"gitVersion":"v1.30.2"}}`, DurationMS: 37}, nil
	}))
	c, e := service.Create(ctx, root, UpsertClusterRequest{Name: "test", ContextName: "ctx"})
	if e != nil {
		t.Fatal(e)
	}
	result, e := service.Test(ctx, c)
	if e != nil || !result.OK || result.LatencyMS != 37 || result.Message != "connected to ctx (v1.30.2)" {
		t.Fatal(result, e)
	}
	fresh, e := service.Get(ctx, c.ID)
	if e != nil || fresh.LastUsedAt == nil {
		t.Fatal(fresh, e)
	}
	if got := strings.Join(calls[len(calls)-1].Args, " "); strings.Contains(got, "--request-timeout 20s") || !strings.Contains(got, "--request-timeout=8s") {
		t.Fatal(got)
	}
	caps := Capabilities{MetricsServer: true, ArgoCD: true, CheckedAt: chronotime.Now()}
	raw, _ := json.Marshal(caps)
	c.Capabilities = raw
	before := len(calls)
	got, e := service.Capabilities(ctx, c, false)
	if e != nil || !got.MetricsServer || !got.ArgoCD || len(calls) != before {
		t.Fatal(got, e)
	}
}
