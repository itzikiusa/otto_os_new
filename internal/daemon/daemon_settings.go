package daemon

import (
	"bytes"
	"encoding/json"
	"net/http"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"

	"otto/internal/access"
	"otto/internal/audit"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/k8s"
	"otto/internal/mcp/caller"
	"otto/internal/meta"
	"otto/internal/settings"
	"otto/internal/state"
)

// mountDaemonSettings exposes the source's flat, owner-only settings object.
// Repository writes are one transaction; live effects run only after durability.
func mountDaemonSettings(router *gin.Engine, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, providers *meta.Registry) gin.HandlerFunc {
	repo := settings.New(store)
	ledger := audit.New(store)
	resolve := awsFullAuthContext(tokens)
	handler := func(c *gin.Context) {
		r := c.Request
		write := r.Method == http.MethodPut
		adminWrite := r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions
		a, e := resolve(r)
		if e != nil {
			WriteProblem(c.Writer, e)
			return
		}
		if a.MCPOnly {
			WriteProblem(c.Writer, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"))
			return
		}
		human := caller.IsHuman(a)
		r = r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && adminWrite}))
		if adminWrite && !human {
			WriteProblem(c.Writer, forbidden("an agent session's credential cannot administer Otto or decide a human approval — a person signed in to Otto must do this"))
			return
		}
		if e = policy.managedWrite(r, a); e != nil {
			WriteProblem(c.Writer, e)
			return
		}
		if a.Scope != nil {
			detail := "share token is scoped to a single session"
			if a.Scope.OTPPending {
				detail = "share requires email-OTP verification"
			}
			WriteProblem(c.Writer, forbidden(detail))
			return
		}
		if e = policy.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Settings, access.Admin, "requires settings:admin"); e != nil {
			WriteProblem(c.Writer, e)
			return
		}
		// Router::route_layer in the source wraps method fallback as well.
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !write {
			c.Header("Allow", "GET,HEAD,PUT")
			c.Status(405)
			c.Writer.WriteHeaderNow()
			return
		}
		var body map[string]json.RawMessage
		if write {
			raw, ok := httpjson.DecodeField(c.Writer, r, httpjson.Field{Kind: httpjson.Map, Element: &httpjson.Field{Kind: httpjson.Value}})
			if !ok {
				return
			}
			if e = json.Unmarshal(raw, &body); e != nil {
				WriteProblem(c.Writer, core.Error{Kind: core.Internal, Detail: e.Error()})
				return
			}
		}
		if !auth.RootAuthority(r.Context(), a.EffectiveUser) {
			WriteProblem(c.Writer, auth.RootRefusal(r.Context()))
			return
		}
		if write {
			var extra []string
			hasExtra := false
			if raw, ok := body[k8s.ExtraPluginsSetting]; ok {
				hasExtra = true
				parsed, rejection := httpjson.ParseField(raw, httpjson.Field{Kind: httpjson.Array, Element: &httpjson.Field{Kind: httpjson.String}})
				if rejection != nil || json.Unmarshal(parsed, &extra) != nil {
					WriteProblem(c.Writer, core.Error{Kind: core.Invalid, Detail: "kubeconfig_exec_plugins must be an array of program names"})
					return
				}
				if refused := k8s.RefusedExtraPlugins(extra); len(refused) > 0 {
					WriteProblem(c.Writer, core.Error{Kind: core.Invalid, Detail: "kubeconfig_exec_plugins may only name a credential plugin by its bare program name, never a path, shell, interpreter or wrapper: " + strings.Join(refused, ", ")})
					return
				}
			}
			if e = repo.PutMany(r.Context(), body); e != nil {
				WriteProblem(c.Writer, e)
				return
			}
			if hasExtra {
				k8s.SetExtraPlugins(extra)
			}
			if raw, ok := body["providers"]; ok {
				providers.Reload(raw)
			}
			if raw, ok := body["disabled_providers"]; ok {
				var names []string
				parsed, rejection := httpjson.ParseField(raw, httpjson.Field{Kind: httpjson.Array, Element: &httpjson.Field{Kind: httpjson.String}})
				if rejection != nil || json.Unmarshal(parsed, &names) != nil {
					names = nil
				}
				providers.SetDisabled(names)
			}
			if raw, ok := body["agent_skip_permissions"]; ok {
				skip := !bytes.Equal(bytes.TrimSpace(raw), []byte("false"))
				overrides, _ := repo.Get(r.Context(), "providers")
				providers.SetSkipPermissions(skip, overrides)
				target := "off"
				if skip {
					target = "on"
				}
				_, _ = ledger.Insert(r.Context(), audit.NewAuditEntry{UserID: &a.EffectiveUser.ID, Action: "agent_skip_permissions.toggle", Target: &target})
			}
			if raw, ok := body["network_listener"]; ok {
				var value map[string]json.RawMessage
				_ = json.Unmarshal(raw, &value)
				target := "off"
				if bytes.Equal(bytes.TrimSpace(value["enabled"]), []byte("true")) {
					target = "on"
				}
				detail := json.RawMessage(bytes.Clone(raw))
				_, _ = ledger.Insert(r.Context(), audit.NewAuditEntry{UserID: &a.EffectiveUser.ID, Action: "network_listener.toggle", Target: &target, Detail: &detail})
			}
			keys := make([]string, 0, len(body))
			for key := range body {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			target := strings.Join(keys, ",")
			detail, _ := json.Marshal(map[string]any{"keys": keys})
			rawDetail := json.RawMessage(detail)
			_, _ = ledger.Insert(r.Context(), audit.NewAuditEntry{UserID: &a.EffectiveUser.ID, Action: "settings.change", Target: &target, Detail: &rawDetail})
		}
		all, e := repo.All(r.Context())
		if e != nil {
			WriteProblem(c.Writer, e)
			return
		}
		writeJSON(c.Writer, r, 200, all)
	}
	router.Any("/api/v1/settings", handler)
	return handler
}
