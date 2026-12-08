package mcp

import (
	"encoding/json"
	"testing"
)

func TestSourceRequestDefaultsAndOptionalNullSemantics(t *testing.T) {
	for _, raw := range []string{`{"name":"n","unknown":"ignored"}`, `["n"]`} {
		var request CreateServerReq
		if err := json.Unmarshal([]byte(raw), &request); err != nil {
			t.Fatal(err)
		}
		if request.Name != "n" || request.Transport != "stdio" || request.InjectionRisk != "medium" || request.DefaultToolAccess != "allow" || request.Enabled || request.Args == nil || request.Env == nil || request.SecretEnv == nil || request.Headers == nil || request.SecretHeaders == nil {
			t.Fatal(request)
		}
	}
	var policy CreatePolicyReq
	if err := json.Unmarshal([]byte(`{"name":"p","effect":"allow"}`), &policy); err != nil || !policy.Enabled || policy.Priority != 100 || policy.MatchJSON != nil {
		t.Fatal(policy, err)
	}
	var update UpdatePolicyReq
	if err := json.Unmarshal([]byte(`{"match":null,"name":null,"priority":null}`), &update); err != nil || update.MatchJSON != nil || update.Name != nil || update.Priority != nil {
		t.Fatal(update, err)
	}
	if err := json.Unmarshal([]byte(`{"match":false}`), &update); err != nil || update.MatchJSON == nil || *update.MatchJSON != false {
		t.Fatal(update, err)
	}
	var invoke InvokeReq
	if err := json.Unmarshal([]byte(`{}`), &invoke); err != nil || invoke.Arguments != nil || invoke.DryRun || invoke.WorkspaceID != nil {
		t.Fatal(invoke, err)
	}
	var nested ImportPoliciesReq
	if err := json.Unmarshal([]byte(`{"policies":[{"name":"p","effect":"allow"}]}`), &nested); err != nil || len(nested.Policies) != 1 || !nested.Policies[0].Enabled || nested.Replace {
		t.Fatal(nested, err)
	}
}
func TestSourceRequestsRejectMistypedMissingDuplicateAndInvalidUnicode(t *testing.T) {
	for _, tc := range []struct {
		raw    string
		target func() any
	}{
		{`{}`, func() any { return &CreateServerReq{} }},
		{`{"name":null}`, func() any { return &CreateServerReq{} }},
		{`{"name":"n","transport":null}`, func() any { return &CreateServerReq{} }},
		{`{"name":"n","args":[null]}`, func() any { return &CreateServerReq{} }},
		{`{"name":"n","env":{"KEY":null}}`, func() any { return &CreateServerReq{} }},
		{`{"name":"n","secret_env":{"K":4,"K":"valid"}}`, func() any { return &CreateServerReq{} }},
		{`{"name":"n","enabled":1}`, func() any { return &CreateServerReq{} }},
		{`{"name":"n","name":"other"}`, func() any { return &CreateServerReq{} }},
		{`{"name":"\ud800"}`, func() any { return &CreateServerReq{} }},
		{`{"priority":1.0}`, func() any { return &UpdatePolicyReq{} }},
		{`{"priority":9223372036854775808}`, func() any { return &UpdatePolicyReq{} }},
		{`{"approved":null}`, func() any { return &DecideReq{} }},
		{`{"entries":null}`, func() any { return &SetAllowlistReq{} }},
		{`{"entries":[{"server_id":"s"}]}`, func() any { return &SetAllowlistReq{} }},
		{`{"policies":[{"effect":"allow"}]}`, func() any { return &ImportPoliciesReq{} }},
	} {
		if err := json.Unmarshal([]byte(tc.raw), tc.target()); err == nil {
			t.Fatal("source mistyped request accepted", tc.raw)
		}
	}
	// Duplicate map entries differ from duplicate struct fields: each map value
	// must type-check, then the last valid value wins.
	var request CreateServerReq
	if err := json.Unmarshal([]byte(`{"name":"n","env":{"K":"one","K":"two"}}`), &request); err != nil || request.Env["K"] != "two" {
		t.Fatal(request.Env, err)
	}
}
