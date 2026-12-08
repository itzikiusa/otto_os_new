package k8shttp

import (
	"context"
	"encoding/json"
	"net/http"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/k8s"
	"strings"
	"testing"
)

func TestActionHTTPRealMutationInvalidationAndAuditBothOutcomes(t *testing.T) {
	mutations := 0
	f := registry(t, fixtureExecutor(func(_ context.Context, i k8s.Invocation) (k8s.CLIOutput, error) {
		if strings.Contains(strings.Join(i.Args, " "), " scale ") {
			mutations++
			return k8s.CLIOutput{Stdout: "scaled"}, nil
		}
		return k8s.CLIOutput{Stdout: `{}`}, nil
	}))
	w := f.req("POST", "clusters", `{"name":"actions","context_name":"ctx"}`)
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var c k8s.Cluster
	_ = json.Unmarshal(w.Body.Bytes(), &c)
	lists := k8s.NewListCache()
	key := k8s.ListCacheKey(c.ID, "pods", nil, nil, nil, false)
	lists.Put(key, k8s.BuildListed("pods", nil, false))
	h, e := NewActions(ActionsOptions{RegistryOptions: RegistryOptions{Options: Options{Resolve: func(*http.Request) (auth.Context, error) { return f.a, nil }, Policy: NewPolicy(f.store, func(*http.Request, auth.Context, string) error { return f.guardErr })}, Store: f.store, Clusters: f.srv}, Lists: lists})
	if e != nil {
		t.Fatal(e)
	}
	f.h = h
	w = f.req("POST", "clusters/"+c.ID+"/actions", `{"action":" scale ","kind":"deployments","ns":"shop","name":"web","params":{"replicas":2}}`)
	if w.Code != 200 || mutations != 1 || lists.Get(key) != nil {
		t.Fatal(w.Code, w.Body.String(), mutations)
	}
	var detail string
	if e = f.store.Reader.QueryRow(`SELECT detail FROM audit_log WHERE action='k8s.action.scale'`).Scan(&detail); e != nil || !strings.Contains(detail, `"ok":true`) || !strings.Contains(detail, `"replicas":2`) {
		t.Fatal(detail, e)
	}
	u, e := identity.New(f.store).Create(context.Background(), "actions-denied", "hash", "Denied", false)
	if e != nil {
		t.Fatal(e)
	}
	if e = access.NewGrantsRepo(f.store).SetGrants(context.Background(), u.ID, []access.Grant{{Feature: access.Kubernetes, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	repo := access.NewResourceAccessRepo(f.store)
	p, e := repo.GetPolicy(context.Background(), access.K8sCluster, c.ID)
	if e != nil {
		t.Fatal(e)
	}
	p.Rules = []access.AccessRule{{ID: core.NewID(), SubjectKind: access.SubjectUser, SubjectID: u.ID, Effect: access.Allow, Operations: []string{"discover"}}}
	if _, e = repo.PutPolicy(context.Background(), p, p.Revision, access.AccessActor{RealUserID: f.a.EffectiveUser.ID}); e != nil {
		t.Fatal(e)
	}
	f.a = auth.Context{RealUser: u, EffectiveUser: u}
	lists.Put(key, k8s.BuildListed("pods", nil, false))
	w = f.req("POST", "clusters/"+c.ID+"/actions", `{"action":"scale","kind":"deployments","ns":"shop","name":"web","params":{"replicas":2}}`)
	if w.Code != 403 || mutations != 1 || lists.Get(key) != nil {
		t.Fatal(w.Code, w.Body.String(), mutations)
	}
	if e = f.store.Reader.QueryRow(`SELECT detail FROM audit_log WHERE user_id=? AND action='k8s.action.scale'`, u.ID).Scan(&detail); e != nil || !strings.Contains(detail, `"ok":false`) || !strings.Contains(detail, "cluster does not allow scale") {
		t.Fatal(detail, e)
	}
	for _, tc := range []struct {
		method, tail, body string
		code               int
		text               string
	}{{"GET", "actions", "", 405, ""}, {"POST", "actions", `{}`, 422, "missing field `action`"}, {"POST", "actions", `{"action":" ","kind":"pods","ns":"shop","name":"pod"}`, 400, "action is required"}, {"POST", "exec", `{"workspace_id":"ws","ns":"shop","pod":"p","command":[null]}`, 422, "expected a string"}, {"POST", "k9s", `{}`, 422, "missing field `workspace_id`"}} {
		w = f.req(tc.method, "clusters/"+c.ID+"/"+tc.tail, tc.body)
		if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.text) {
			t.Fatal(tc, w.Code, w.Body.String())
		}
	}
}
