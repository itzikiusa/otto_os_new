package sharemanagement

import "otto/internal/access"

// RouteDecision is the source global feature axis, separate from credential
// class, scope, local handler ownership and router method admission.
type RouteDecision struct {
	Exempt     bool
	Feature    access.Feature
	Capability access.Capability
}

// RoutePolicy uses matched source templates. GET alone receives View, including
// the source's pure unsupported-method decision; the actual router still405s
// unsupported verbs before calling this policy. Unknown templates fail closed.
func RoutePolicy(method, pattern string) (RouteDecision, bool) {
	switch pattern {
	case "/api/v1/sessions/{id}/share", "/api/v1/sessions/{id}/shares":
		need := access.Edit
		if method == "GET" {
			need = access.View
		}
		return RouteDecision{Feature: access.Agents, Capability: need}, true
	case "/api/v1/auth/shares", "/api/v1/auth/shares/{share_id}", "/api/v1/auth/shares/revoke-all", "/api/v1/email-sender", "/api/v1/email-sender/verify":
		return RouteDecision{Exempt: true}, true
	case "/api/v1/security-posture", "/api/v1/audit-log":
		return RouteDecision{Feature: access.Settings, Capability: access.Admin}, true
	}
	return RouteDecision{}, false
}
