package sharemanagement

import (
	"otto/internal/access"
	"testing"
)

func TestSourceShareRoutesHaveCorrectPolicy(t *testing.T) {
	for _, v := range []struct {
		method, path string
		want         RouteDecision
	}{
		{"POST", "/api/v1/sessions/{id}/share", RouteDecision{Feature: access.Agents, Capability: access.Edit}},
		{"GET", "/api/v1/sessions/{id}/shares", RouteDecision{Feature: access.Agents, Capability: access.View}},
		{"POST", "/api/v1/sessions/{id}/shares", RouteDecision{Feature: access.Agents, Capability: access.Edit}},
		{"DELETE", "/api/v1/auth/shares/{share_id}", RouteDecision{Exempt: true}},
		{"GET", "/api/v1/auth/shares", RouteDecision{Exempt: true}},
		{"POST", "/api/v1/auth/shares/revoke-all", RouteDecision{Exempt: true}},
	} {
		got, ok := RoutePolicy(v.method, v.path)
		if !ok || got != v.want {
			t.Fatal(v.method, v.path, got, ok, v.want)
		}
	}
}
func TestShareRoutePolicyHEADAndUnknownRemainClosed(t *testing.T) {
	if got, ok := RoutePolicy("HEAD", "/api/v1/sessions/{id}/shares"); !ok || got.Capability != access.Edit {
		t.Fatal(got, ok)
	}
	if _, ok := RoutePolicy("GET", "/api/v1/unreviewed"); ok {
		t.Fatal("unknown route must not inherit an exemption")
	}
}
