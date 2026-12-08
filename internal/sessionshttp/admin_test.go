package sessionshttp

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/audit"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
)

func adminFixture(t *testing.T) *fixture {
	t.Helper()
	f := setup(t)
	core := f.handler.(*handler)
	h, e := NewAdmin(AdminOptions{Store: f.store, Manager: f.manager, Audit: audit.New(f.store), Resolve: core.o.Resolve, Policy: core.o.Policy})
	if e != nil {
		t.Fatal(e)
	}
	f.handler = h
	return f
}
func adminResponse(t *testing.T, w interface{ Bytes() []byte }) map[string]json.RawMessage {
	t.Helper()
	v := map[string]json.RawMessage{}
	if e := json.Unmarshal(w.Bytes(), &v); e != nil {
		t.Fatal(e)
	}
	return v
}
func TestAdminOverviewSourceProjectionKeysetAndUsersAdmin(t *testing.T) {
	f := adminFixture(t)
	ctx := context.Background()
	g := access.NewGrantsRepo(f.store)
	if e := g.SetGrants(ctx, f.users["outsider"].ID, []access.Grant{{Feature: access.Users, Capability: access.Admin}}); e != nil {
		t.Fatal(e)
	}
	ids := []string{}
	for i := 0; i < 5; i++ {
		s, e := f.repo.Create(ctx, sessionsrepo.NewSession{WorkspaceID: f.ws.ID, Kind: sessionmodel.Agent, Provider: "offline-fixture", Title: "row", CWD: f.ws.RootPath, CreatedBy: f.users["other"].ID, Meta: json.RawMessage(`{}`)})
		if e != nil {
			t.Fatal(e)
		}
		ids = append(ids, s.ID)
	}
	if e := f.repo.SetArchived(ctx, ids[0], true); e != nil {
		t.Fatal(e)
	}
	// Source overview deliberately projects raw string columns without decoding
	// metadata or timestamps. It remains usable to diagnose corrupt rows.
	if _, e := f.store.Writer.Exec(`UPDATE sessions SET meta_json='{"opaque":"\ud800"}',created_at='raw-time' WHERE id=?`, ids[1]); e != nil {
		t.Fatal(e)
	}
	seen := map[string]bool{}
	path := "/api/v1/admin/sessions?limit=2"
	for {
		w := f.call(t, "outsider", "GET", path, "")
		expect(t, w, 200)
		v := adminResponse(t, w.Body)
		var page []map[string]any
		if e := json.Unmarshal(v["sessions"], &page); e != nil {
			t.Fatal(e)
		}
		if len(page) > 2 {
			t.Fatal(page)
		}
		for _, row := range page {
			id := row["id"].(string)
			if seen[id] {
				t.Fatal("duplicate keyset row")
			}
			seen[id] = true
			if row["owner_username"] != "other" {
				t.Fatal(row)
			}
			if _, ok := row["meta"]; ok {
				t.Fatal("full row leaked into overview")
			}
		}
		var cursor string
		if raw, ok := v["next_cursor"]; ok {
			if e := json.Unmarshal(raw, &cursor); e != nil {
				t.Fatal(e)
			}
		}
		if cursor == "" {
			break
		}
		path = "/api/v1/admin/sessions?limit=2&cursor=" + cursor
	}
	if len(seen) != 4 || seen[ids[0]] {
		t.Fatalf("default page scope=%v", seen)
	}
	w := f.call(t, "outsider", "GET", "/api/v1/admin/sessions?include_archived=true", "")
	expect(t, w, 200)
	v := adminResponse(t, w.Body)
	var page []map[string]any
	_ = json.Unmarshal(v["sessions"], &page)
	if len(page) != 5 {
		t.Fatal(w.Body.String())
	}
	if _, ok := v["next_cursor"]; ok {
		t.Fatal("cursor on last page")
	}
	expect(t, f.call(t, "owner", "GET", "/api/v1/admin/sessions", ""), 403)
	expect(t, f.call(t, "outsider", "HEAD", "/api/v1/admin/sessions", ""), 200)
	expect(t, f.call(t, "outsider", "GET", "/api/v1/admin/sessions?cursor=bogus", ""), 400)
	expect(t, f.call(t, "outsider", "GET", "/api/v1/admin/sessions?include_archived=1", ""), 400)
	// Source validates cursor structure, not the timestamp's RFC3339 grammar.
	expect(t, f.call(t, "outsider", "GET", "/api/v1/admin/sessions?cursor="+hex.EncodeToString([]byte("not-a-date|id|more")), ""), 200)
	expect(t, f.call(t, "outsider", "GET", "/api/v1/admin/sessions?cursor=ff7c61", ""), 400)
}
func TestAdminTerminateRemoveRealPTYEvictionAndAudit(t *testing.T) {
	f := adminFixture(t)
	ctx := context.Background()
	if e := access.NewGrantsRepo(f.store).SetGrants(ctx, f.users["outsider"].ID, []access.Grant{{Feature: access.Users, Capability: access.Admin}}); e != nil {
		t.Fatal(e)
	}
	s := f.shell(t, "other", "sleep 20")
	evict := f.manager.EvictSignal(s.ID)
	defer evict.Close()
	path := "/api/v1/admin/sessions/" + s.ID
	expect(t, f.call(t, "owner", "POST", path+"/terminate", ""), 403)
	expect(t, f.call(t, "root", "POST", path+"/terminate", "", "X-Fixture-Agent", s.ID), 403)
	expect(t, f.call(t, "outsider", "POST", path+"/terminate", ""), 204)
	deadline, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if e := evict.Recv(deadline); e != nil {
		t.Fatal(e)
	}
	stored, e := f.manager.Get(ctx, s.ID)
	if e != nil || stored.Status != sessionmodel.Exited || f.manager.IsLive(s.ID) {
		t.Fatalf("termination=%+v %v", stored, e)
	}
	entries, e := audit.New(f.store).List(ctx, audit.AuditLogQuery{})
	if e != nil || len(entries) != 1 {
		t.Fatalf("audit=%v %v", entries, e)
	}
	entry := entries[0]
	if entry.Action != "session.terminated" || entry.UserID == nil || *entry.UserID != f.users["outsider"].ID || entry.Target == nil || *entry.Target != s.ID || entry.Detail == nil || !strings.Contains(string(*entry.Detail), f.users["other"].ID) {
		t.Fatalf("audit=%+v", entry)
	}
	expect(t, f.call(t, "outsider", "POST", path+"/remove", ""), 204)
	if _, e = f.manager.Get(ctx, s.ID); e == nil {
		t.Fatal("adminremove retained row")
	}
	expect(t, f.call(t, "outsider", "POST", path+"/terminate", ""), 404)
	entries, e = audit.New(f.store).List(ctx, audit.AuditLogQuery{})
	if e != nil || len(entries) != 2 {
		t.Fatalf("auditremove=%v %v", entries, e)
	}
	// Shares never gain admin reads even when their owner holds Users:Admin.
	expect(t, f.call(t, "root", "GET", "/api/v1/admin/sessions", "", "X-Fixture-Share", s.ID, "X-Fixture-Role", "editor"), 403)
	expect(t, f.call(t, "root", http.MethodOptions, "/api/v1/admin/sessions", ""), 405)
}

func TestAdminAuditFailureRemainsBestEffortAfterActualTermination(t *testing.T) {
	f := adminFixture(t)
	s := f.shell(t, "other", "sleep 20")
	warned := 0
	f.handler.(*adminHandler).o.Warn = func(action string, e error) {
		if action != "session.terminated" || e == nil {
			t.Errorf("warning %s %v", action, e)
		}
		warned++
	}
	if _, e := f.store.Writer.Exec(`CREATE TRIGGER fixture_audit_failure BEFORE INSERT ON audit_log BEGIN SELECT RAISE(FAIL,'fixture-audit-unavailable'); END`); e != nil {
		t.Fatal(e)
	}
	expect(t, f.call(t, "root", "POST", "/api/v1/admin/sessions/"+s.ID+"/terminate", ""), 204)
	if warned != 1 || f.manager.IsLive(s.ID) {
		t.Fatalf("warned=%d live=%v", warned, f.manager.IsLive(s.ID))
	}
	row, e := f.manager.Get(context.Background(), s.ID)
	if e != nil || row.Status != sessionmodel.Exited {
		t.Fatalf("row=%+v %v", row, e)
	}
}
