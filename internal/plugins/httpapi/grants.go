package httpapi

import (
	"encoding/json"
	"net/http"

	"otto/internal/access"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/serdejson"
)

type grantEntry struct {
	Feature    string `json:"feature"`
	Capability string `json:"capability"`
}

func grantEntries(grants []access.PluginGrant) []grantEntry {
	out := make([]grantEntry, 0, len(grants))
	for _, g := range grants {
		out = append(out, grantEntry{g.Plugin, g.Capability.String()})
	}
	return out
}
func (h *Handler) pluginGrants(w http.ResponseWriter, r *http.Request, id string, actor identity.User) {
	entry := httpjson.Schema{Name: "GrantEntry", Fields: []httpjson.Field{{Name: "feature", Kind: httpjson.String, Required: true}, {Name: "capability", Kind: httpjson.String, Required: true}}}
	var fields map[string]json.RawMessage
	if r.Method == "PUT" {
		var ok bool
		fields, ok = httpjson.Decode(w, r, httpjson.Schema{Name: "UserGrantsReq", Fields: []httpjson.Field{{Name: "grants", Kind: httpjson.Array, Required: true, Element: &httpjson.Field{Kind: httpjson.Struct, Schema: &entry}}}})
		if !ok {
			return
		}
		// Json<UserGrantsReq> precedes require_root and target-user lookup in
		// the source handler. No database reads or writes occur before this gate.
		if !actor.IsRoot {
			fail(w, r, core.Forbidden, "requires root")
			return
		}
	}
	if _, err := identity.New(h.o.Store).Get(r.Context(), id); err != nil {
		problem(w, r, err)
		return
	}
	old, err := h.o.Grants.PluginGrantsFor(r.Context(), id)
	if err != nil {
		problem(w, r, err)
		return
	}
	if r.Method == "GET" || r.Method == "HEAD" {
		jsonResponse(w, r, 200, map[string]any{"grants": grantEntries(old)})
		return
	}
	var rawEntries []json.RawMessage
	if err := json.Unmarshal(fields["grants"], &rawEntries); err != nil {
		fail(w, r, core.Invalid, err.Error())
		return
	}
	entries := make([]grantEntry, 0, len(rawEntries))
	for _, rawEntry := range rawEntries {
		// Preserve Serde's exact field names and struct-array representation;
		// re-decoding the raw object into a Go struct would case-fold unknown keys.
		known, err := serdejson.Parse(rawEntry, entry)
		if err != nil {
			fail(w, r, core.Invalid, err.Error())
			return
		}
		entries = append(entries, grantEntry{Feature: *httpjson.StringField(known, "feature"), Capability: *httpjson.StringField(known, "capability")})
	}
	grants := make([]access.PluginGrant, 0, len(entries))
	for _, g := range entries {
		cap, ok := access.ParseCapability(g.Capability)
		if !ok {
			fail(w, r, core.Invalid, "unknown capability '"+g.Capability+"'")
			return
		}
		grants = append(grants, access.PluginGrant{Plugin: g.Feature, Capability: cap})
	}
	if err := h.o.Grants.SetPluginGrants(r.Context(), id, grants); err != nil {
		problem(w, r, err)
		return
	}
	h.recordAudit(r.Context(), AuditEntry{actor.ID, "plugin_grant.changed", id, map[string]any{"old": grantEntries(old), "new": grantEntries(grants)}})
	jsonResponse(w, r, 200, map[string]any{"grants": grantEntries(grants)})
}

// capabilities mirrors routes/grants.rs: the same map holds built-in feature
// keys and every installed plugin slug, even while a plugin is disabled.
func (h *Handler) capabilities(w http.ResponseWriter, r *http.Request, user identity.User) {
	caps := make(map[string]string)
	for _, feature := range access.Features() {
		cap, err := h.o.Grants.CapabilityOf(r.Context(), user, feature)
		if err != nil {
			problem(w, r, err)
			return
		}
		caps[feature.String()] = cap.String()
	}
	rows, err := h.o.Manager.Registry().List(r.Context())
	if err != nil {
		problem(w, r, err)
		return
	}
	for _, p := range rows {
		cap, err := h.o.Grants.CapabilityOfPlugin(r.Context(), user, p.Slug)
		if err != nil {
			problem(w, r, err)
			return
		}
		caps[p.Slug] = cap.String()
	}
	jsonResponse(w, r, 200, map[string]any{"capabilities": caps})
}
