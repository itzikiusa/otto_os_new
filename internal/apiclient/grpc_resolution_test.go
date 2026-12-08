//go:build !otto_apiclient_disabled

package apiclient

import (
	"context"
	"encoding/json"
	"errors"
	grpcclient "otto/internal/apiclient/grpc"
	"otto/internal/core"
	"strings"
	"testing"
)

func TestGRPCMessageSourceSubstitutionEscapingAndTypes(t *testing.T) {
	vars := map[string]any{"tenant": "a\"b\n\\&"}
	body, e := SubstituteGRPCMessage(`{"tenant":"{{tenant}}","nested":["{{tenant}}",true,3]}`, vars)
	if e != nil {
		t.Fatal(e)
	}
	var v map[string]any
	if e = json.Unmarshal([]byte(body), &v); e != nil {
		t.Fatal(e)
	}
	if v["tenant"] != vars["tenant"] || v["nested"].([]any)[0] != vars["tenant"] || v["nested"].([]any)[1] != true || v["nested"].([]any)[2] != float64(3) {
		t.Fatal(body)
	}
	if _, e = SubstituteGRPCMessage("{broken", vars); e == nil || !strings.Contains(e.Error(), "Invalid gRPC message JSON:") {
		t.Fatal(e)
	}
	if body, e = SubstituteGRPCMessage("", vars); e != nil || body != "{}" {
		t.Fatal(body, e)
	}
}
func TestGRPCResolvesRealEnvironmentSecretBindingAndWorkspace(t *testing.T) {
	repo := testRepo(t)
	ss := &memorySecrets{values: map[string]string{}}
	executor := newTestExecutor(t, repo, ss)
	defer executor.Close()
	ctx := context.Background()
	env, e := repo.SaveEnvironment(ctx, "w1", "", UpsertEnvironment{Name: "dev", Variables: map[string]any{"host": "http://127.0.0.1:50051", "tenant": "plain"}, SecretKeys: func() *[]string { v := []string{"token"}; return &v }(), SecretValues: map[string]string{"token": "stored-token"}}, ss)
	if e != nil {
		t.Fatal(e)
	}
	opts := GRPCResolutionOptions{EnvironmentID: &env.ID, Vars: map[string]any{"tenant": "override"}}
	body := `{"tenant":"{{tenant}}"}`
	resolved, e := executor.ResolveGRPC(ctx, "w1", Actor{}, "{{host}}", []grpcclient.KV{{Key: "x-tenant", Value: "{{tenant}}"}}, &body, opts)
	if e != nil {
		t.Fatal(e)
	}
	if resolved.URL != "http://127.0.0.1:50051" || resolved.Headers[0].Value != "override" || resolved.Body == nil || *resolved.Body != `{"tenant":"override"}` {
		t.Fatal(resolved)
	}
	headers := []grpcclient.KV{{Key: "authorization", Value: "Bearer {{token}}"}}
	if _, e = executor.ResolveGRPC(ctx, "w1", Actor{}, resolved.URL, headers, nil, opts); e == nil || !strings.Contains(e.Error(), "needs_confirm=new_host") {
		t.Fatal(e)
	}
	opts.ConfirmNewHost = true
	if _, e = executor.ResolveGRPC(ctx, "w1", Actor{Agent: true}, resolved.URL, headers, nil, opts); e == nil {
		t.Fatal("agent self-confirmed")
	}
	resolved, e = executor.ResolveGRPC(ctx, "w1", Actor{}, resolved.URL, headers, nil, opts)
	if e != nil || resolved.Headers[0].Value != "Bearer stored-token" {
		t.Fatal(resolved, e)
	}
	if _, e = executor.ResolveGRPC(ctx, "w2", Actor{}, resolved.URL, headers, nil, opts); e == nil {
		t.Fatal("foreign workspace environment accepted")
	}
	opts.Vars = []any{}
	if _, e = executor.ResolveGRPC(ctx, "w1", Actor{}, resolved.URL, nil, nil, opts); e == nil || !strings.Contains(e.Error(), "vars must be a JSON object") {
		t.Fatal(e)
	}
}
func TestGRPCErrorScrubOnlySourceClasses(t *testing.T) {
	for _, kind := range []core.Kind{core.Invalid, core.Upstream} {
		e := ScrubGRPCError(core.Error{Kind: kind, Detail: "stored-token"}, []string{"stored-token"})
		var c core.Error
		if !errors.As(e, &c) || c.Kind != kind || strings.Contains(c.Detail, "stored-token") {
			t.Fatal(e)
		}
	}
	e := ScrubGRPCError(core.Error{Kind: core.Conflict, Detail: "stored-token"}, []string{"stored-token"})
	if !strings.Contains(e.Error(), "stored-token") {
		t.Fatal("source non-scrub class changed")
	}
}
