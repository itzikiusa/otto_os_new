package k8shttp

import (
	"net/http/httptest"
	"otto/internal/httpjson"
	"otto/internal/k8s"
	"strings"
	"testing"
)

func TestIndependentK8sSourcePositionalTrailingNamespaceDefault(t *testing.T) {
	var create k8s.UpsertClusterRequest
	r := httptest.NewRequest("POST", "/", strings.NewReader(`["cluster",null,null,"ctx",null,null,null]`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	if !decode(w, r, createSchema(false), &create) {
		t.Fatal("source Upsert #[serde(default)] known_namespaces omitted positional slot rejected", w.Code, w.Body.String())
	}
	if create.Name != "cluster" || create.ContextName != "ctx" || create.KnownNamespaces != nil {
		t.Fatal(create)
	}
	var patch k8s.PatchClusterRequest
	r = httptest.NewRequest("PATCH", "/", strings.NewReader(`[null,null,null,null,null,null]`))
	r.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	if !decode(w, r, httpjson.Schema{Name: "PatchK8sClusterReq", Fields: clusterFields()}, &patch) {
		t.Fatal("source Patch trailing known_namespaces default rejected", w.Code, w.Body.String())
	}
	if patch.KnownNamespaces != nil {
		t.Fatal(patch)
	}
}
func TestIndependentK8sOnlySourceExplicitDefaultsMarked(t *testing.T) {
	s := createSchema(false)
	for _, f := range s.Fields {
		want := f.Name == "source" || f.Name == "known_namespaces"
		if f.Default != want {
			t.Errorf("source default for %s =%v want%v", f.Name, f.Default, want)
		}
	}
	for _, f := range createSchema(true).Fields {
		if f.Default {
			t.Errorf("source Import option %s has no serde(default)", f.Name)
		}
	}
}
