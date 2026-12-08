package k8s

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/state"
)

func clusterStore(t *testing.T) *state.Store {
	t.Helper()
	s, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	return s
}
func newCluster(id string, source ClusterSource) NewCluster {
	return NewCluster{ID: id, Name: " cluster-" + id + " ", Source: source, KubeconfigPath: ptr("/synthetic/kube.yaml"), ContextName: "ctx", DefaultNamespace: ptr("default"), Environment: connectionsrepo.Staging, Color: ptr(" #f00 "), Params: json.RawMessage(`{"eks_region":"eu-west-1"}`)}
}
func clearString() **string         { var p *string; return &p }
func stringPatch(s string) **string { p := &s; return &p }
func TestClusterRepoRoundtripParamsPatchRecencyDeleteAndWireShape(t *testing.T) {
	ctx := context.Background()
	repo := NewClustersRepo(clusterStore(t))
	c, e := repo.Create(ctx, newCluster("a", Imported))
	if e != nil {
		t.Fatal(e)
	}
	if c.Name != "cluster-a" || c.Color == nil || *c.Color != "#f00" || c.Environment != connectionsrepo.Staging || !c.Source.OttoOwnedKubeconfig() || c.Capabilities != nil {
		t.Fatal(c)
	}
	up, e := repo.Update(ctx, c.ID, ClusterPatch{Name: ptr(" renamed "), Color: clearString(), DefaultNamespace: clearString()})
	if e != nil || up.Name != "renamed" || up.Color != nil || up.DefaultNamespace != nil || up.ContextName != "ctx" || !strings.Contains(string(up.Params), `"eks_region":"eu-west-1"`) {
		t.Fatal(up, e)
	}
	list := []string{"ns-a"}
	if _, e = repo.Update(ctx, c.ID, ClusterPatch{KnownNamespaces: &list}); e != nil {
		t.Fatal(e)
	}
	up, e = repo.Update(ctx, c.ID, ClusterPatch{Color: stringPatch(" #0f0 ")})
	if e != nil || up.Color == nil || *up.Color != "#0f0" || len(up.KnownNamespaces) != 1 || up.KnownNamespaces[0] != "ns-a" || up.Name != "renamed" {
		t.Fatal(up, e)
	}
	_, e = repo.Update(ctx, "missing", ClusterPatch{})
	errorKind(t, e, core.NotFound)
	if e = repo.SetCapabilities(ctx, c.ID, json.RawMessage(`{"metrics_server":true}`)); e != nil {
		t.Fatal(e)
	}
	if e = repo.Touch(ctx, c.ID); e != nil {
		t.Fatal(e)
	}
	c, e = repo.Get(ctx, c.ID)
	if e != nil || c.LastUsedAt == nil || string(c.Capabilities) != `{"metrics_server":true}` {
		t.Fatal(c, e)
	}
	if _, e = repo.Create(ctx, newCluster("b", Kubeconfig)); e != nil {
		t.Fatal(e)
	}
	all, e := repo.List(ctx)
	if e != nil || len(all) != 2 {
		t.Fatal(all, e)
	}
	deleted, e := repo.Delete(ctx, c.ID)
	if e != nil || deleted.ID != "a" {
		t.Fatal(deleted, e)
	}
	_, e = repo.Get(ctx, "a")
	errorKind(t, e, core.NotFound)
	wire := Cluster{ID: "x", Name: "n", Source: Kubeconfig, ContextName: "c", Params: json.RawMessage(`{}`), KnownNamespaces: []string{}}
	raw, e := json.Marshal(wire)
	if e != nil {
		t.Fatal(e)
	}
	var m map[string]any
	if e = json.Unmarshal(raw, &m); e != nil {
		t.Fatal(e)
	}
	for _, key := range []string{"kubeconfig_path", "capabilities", "default_namespace", "aws_account_id", "color", "last_used_at"} {
		if _, present := m[key]; present {
			t.Fatal("optional key serialized", key)
		}
	}
	if m["created_by"] != nil || m["environment"] != "dev" {
		t.Fatal(m)
	}
}
func TestClusterConcurrentPatchesMergeCurrentParamsAndListsSkipCorruptRows(t *testing.T) {
	ctx := context.Background()
	s := clusterStore(t)
	repo := NewClustersRepo(s)
	if _, e := repo.Create(ctx, newCluster("a", Kubeconfig)); e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	errors := make(chan error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, e := repo.Update(ctx, "a", ClusterPatch{Name: ptr("renamed")})
		errors <- e
	}()
	go func() {
		defer wg.Done()
		list := []string{"ns-a"}
		_, e := repo.Update(ctx, "a", ClusterPatch{KnownNamespaces: &list})
		errors <- e
	}()
	wg.Wait()
	close(errors)
	for e := range errors {
		if e != nil {
			t.Fatal(e)
		}
	}
	c, e := repo.Get(ctx, "a")
	if e != nil || c.Name != "renamed" || len(c.KnownNamespaces) != 1 || !strings.Contains(string(c.Params), `"eks_region":"eu-west-1"`) {
		t.Fatal(c, e)
	}
	if _, e = repo.Create(ctx, newCluster("b", Imported)); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Writer.ExecContext(ctx, "UPDATE k8s_clusters SET params_json='invalid' WHERE id='b'"); e != nil {
		t.Fatal(e)
	}
	_, e = repo.Get(ctx, "b")
	errorKind(t, e, core.Internal)
	list, e := repo.List(ctx)
	if e != nil || len(list) != 1 || list[0].ID != "a" {
		t.Fatal(list, e)
	}
	if _, e = repo.Update(ctx, "b", ClusterPatch{Color: stringPatch("blue")}); e != nil {
		t.Fatal("source json_patch repairs invalid params", e)
	}
}
