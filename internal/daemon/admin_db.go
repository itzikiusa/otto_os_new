package daemon

import (
	"context"
	"encoding/json"
	"sync/atomic"

	"github.com/gin-gonic/gin"
	"otto/internal/access"
	"otto/internal/audit"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/mcp/caller"
	"otto/internal/serdejson"
	"otto/internal/state"
)

type adminDBStats struct {
	SizeBytes           int64  `json:"size_bytes"`
	FreeBytes           int64  `json:"free_bytes"`
	AutoVacuum          int64  `json:"auto_vacuum"`
	Compacting          bool   `json:"compacting"`
	CompactionScheduled bool   `json:"compaction_scheduled"`
	EstimatedOfflineMS  uint64 `json:"estimated_offline_ms"`
}
type adminDBScheduled struct {
	CompactionScheduled bool   `json:"compaction_scheduled"`
	EstimatedOfflineMS  uint64 `json:"estimated_offline_ms"`
}

var adminDBCompactAtVariants = []string{"now", "next_restart", "cancel"}

var adminDBCompactSchema = httpjson.Schema{Name: "CompactReq", Fields: []httpjson.Field{{Name: "confirm", Kind: httpjson.Bool, Default: true}, {Name: "at", Kind: httpjson.Enum, Variants: adminDBCompactAtVariants, Default: true}}}

// This file path comes from the application's actual Store, never caller input.
func adminDBPath(ctx context.Context, s *state.Store) (string, error) {
	rows, e := s.Reader.QueryContext(ctx, "PRAGMA database_list")
	if e != nil {
		return "", e
	}
	defer rows.Close()
	for rows.Next() {
		var seq int
		var name, path string
		if e = rows.Scan(&seq, &name, &path); e != nil {
			return "", e
		}
		if name == "main" && path != "" {
			return path, nil
		}
	}
	if e = rows.Err(); e != nil {
		return "", e
	}
	return "", core.Error{Kind: core.Internal, Detail: "daemon: owned SQLite file path is required"}
}

// Synchronous work remains inside applicationIngress's accepted-request lease.
// Close cancels SQLite IO and joins the real request before releasing its Store.
func mountAdminDB(router *gin.Engine, store *state.Store, tokens *auth.Repo, policy authRoutePolicy) gin.HandlerFunc {
	resolve := awsFullAuthContext(tokens)
	ledger := audit.New(store)
	var compacting atomic.Bool
	handler := func(c *gin.Context) {
		r := c.Request
		statsRoute := r.URL.EscapedPath() == "/api/v1/admin/db/stats"
		adminWrite := r.Method != "GET" && r.Method != "HEAD" && r.Method != "OPTIONS"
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
		if (statsRoute && r.Method != "GET" && r.Method != "HEAD") || (!statsRoute && r.Method != "POST") {
			allow := "POST"
			if statsRoute {
				allow = "GET,HEAD"
			}
			c.Header("Allow", allow)
			c.Status(405)
			c.Writer.WriteHeaderNow()
			return
		}
		var body map[string]json.RawMessage
		if !statsRoute {
			var ok bool
			body, ok = httpjson.Decode(c.Writer, r, adminDBCompactSchema)
			if !ok {
				return
			}
		}
		if !auth.RootAuthority(r.Context(), a.EffectiveUser) {
			WriteProblem(c.Writer, auth.RootRefusal(r.Context()))
			return
		}
		db, e := adminDBPath(r.Context(), store)
		if e != nil {
			WriteProblem(c.Writer, e)
			return
		}
		if statsRoute {
			s, e := state.MaintenanceStats(r.Context(), store)
			if e != nil {
				WriteProblem(c.Writer, e)
				return
			}
			writeJSON(c.Writer, r, 200, adminDBStats{s.SizeBytes(), s.FreeBytes(), s.AutoVacuum, compacting.Load(), state.CompactionScheduled(db, s), state.EstimateOfflineCompactMS(s)})
			return
		}
		confirm := httpjson.BoolField(body, "confirm")
		if confirm == nil || !*confirm {
			WriteProblem(c.Writer, core.Error{Kind: core.Invalid, Detail: "compact requires an explicit confirm: true"})
			return
		}
		at := "now"
		if raw, present := body["at"]; present {
			parsed, parseErr := serdejson.ParseEnum(raw, adminDBCompactAtVariants)
			if parseErr != nil {
				WriteProblem(c.Writer, core.Error{Kind: core.Internal, Detail: "parse validated compaction timing: " + parseErr.Error()})
				return
			}
			at = parsed
		}
		if at != "now" {
			if e = state.CheckCompactionProfile(db); e != nil {
				WriteProblem(c.Writer, core.Error{Kind: core.Internal, Detail: e.Error()})
				return
			}
			action := "db.compact_cancelled"
			if at == "next_restart" {
				action = "db.compact_scheduled"
				e = state.RequestCompaction(db)
			} else {
				state.CancelCompactionRequest(db)
			}
			if e != nil {
				WriteProblem(c.Writer, core.Error{Kind: core.Internal, Detail: e.Error()})
				return
			}
			s, e := state.MaintenanceStats(r.Context(), store)
			if e != nil {
				WriteProblem(c.Writer, e)
				return
			}
			_, _ = ledger.Insert(r.Context(), audit.NewAuditEntry{UserID: &a.EffectiveUser.ID, Action: action})
			writeJSON(c.Writer, r, 200, adminDBScheduled{state.CompactionScheduled(db, s), state.EstimateOfflineCompactMS(s)})
			return
		}
		if e = state.CheckCompactionProfile(db); e != nil {
			WriteProblem(c.Writer, core.Error{Kind: core.Internal, Detail: e.Error()})
			return
		}
		if !compacting.CompareAndSwap(false, true) {
			WriteProblem(c.Writer, core.Error{Kind: core.Conflict, Detail: "a compaction is already running"})
			return
		}
		defer compacting.Store(false)
		report, e := state.MaintenanceCompact(r.Context(), store)
		if e != nil {
			WriteProblem(c.Writer, e)
			return
		}
		raw, _ := json.Marshal(report)
		detail := json.RawMessage(raw)
		_, _ = ledger.Insert(r.Context(), audit.NewAuditEntry{UserID: &a.EffectiveUser.ID, Action: "db.compact", Detail: &detail})
		writeJSON(c.Writer, r, 200, report)
	}
	router.GET("/api/v1/admin/db/stats", handler)
	router.HEAD("/api/v1/admin/db/stats", handler)
	router.POST("/api/v1/admin/db/compact", handler)
	return handler
}
