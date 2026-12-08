package workflows

import (
	"strings"
	"testing"
)

func TestSourceRequestDefaultsAndStreamingBoundaries(t *testing.T) {
	t.Parallel()
	create, e := ParseCreateRequest([]byte(`{"name":"Flow"}`))
	if e != nil || create.Name != "Flow" || create.Graph != nil || create.Instructions != nil || create.Description != nil {
		t.Fatalf("create %+v %v", create, e)
	}
	update, e := ParseUpdateRequest([]byte(`{}`))
	if e != nil || update.Graph != nil || update.Name != nil || update.OnRestart != nil {
		t.Fatalf("update %+v %v", update, e)
	}
	run, e := ParseRunRequest([]byte(`{}`))
	if e != nil || run.Input != nil || run.OnlyNode || run.StartNode != nil || run.ReviewMode != nil {
		t.Fatalf("run %+v %v", run, e)
	}
	run, e = ParseRunRequest([]byte(`{"input":null}`))
	if e != nil || run.Input != nil {
		t.Fatalf("Option Value null %+v %v", run, e)
	}
	trigger, e := ParseCreateTriggerRequest([]byte(`{"kind":"schedule"}`))
	if e != nil || !trigger.Enabled || string(trigger.Spec) != "null" {
		t.Fatalf("trigger %+v %v", trigger, e)
	}
	for _, tc := range []struct {
		raw   string
		parse func([]byte) error
	}{
		{`{"name":false,"later":]}`, func(raw []byte) error {
			_, e := ParseCreateRequest(raw)
			if e != nil {
				return e
			}
			return nil
		}},
		{`{"only_node":"yes","later":]}`, func(raw []byte) error {
			_, e := ParseRunRequest(raw)
			if e != nil {
				return e
			}
			return nil
		}},
		{`{"kind":"schedule","enabled":null,"later":]}`, func(raw []byte) error {
			_, e := ParseCreateTriggerRequest(raw)
			if e != nil {
				return e
			}
			return nil
		}},
	} {
		if e := tc.parse([]byte(tc.raw)); e == nil || !strings.Contains(e.Error(), "invalid type") {
			t.Fatalf("early type error %q: %v", tc.raw, e)
		}
	}
	if _, e := ParseCreateRequest([]byte(`{"name":"x","graph":{"nodes":false}}`)); e == nil {
		t.Fatal("nested graph schema")
	}
	if _, e := ParseApprovalRequest([]byte(`{"node_id":"gate"}`)); e == nil {
		t.Fatal("approved is required")
	}
	if r, e := ParseApprovalRequest([]byte(`{"node_id":"gate","approved":false,"expected_detail_version":"v1"}`)); e != nil || r.Approved || r.ExpectedDetailVersion == nil || *r.ExpectedDetailVersion != "v1" {
		t.Fatalf("deny %+v %v", r, e)
	}
}
