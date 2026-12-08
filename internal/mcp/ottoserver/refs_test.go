package ottoserver

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/mcp/agentrefs"
	"otto/internal/mcp/outward"
	"otto/internal/mcp/selfcall"
	"otto/internal/orderedjson"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

const sourceWS = "01KZTKNK3Z8N6VD9Q0MTDQSJ3V"
const otherWS = "01KZTKNK3Z8N6VD9Q0MTDQSJ3W"
const sourceConnection = "01KZTKNK3Z8N6VD9Q0MTDQSJ3X"

func ordered(t *testing.T, raw string) any {
	t.Helper()
	v, e := orderedjson.Decode([]byte(raw))
	if e != nil {
		t.Fatal(e)
	}
	return v
}

// The response bodies here are explicit source-shaped protocol fixtures. They
// certify reference argument rewriting, not a native feature's list authority.
func TestReferenceResolverSourceLookupAndPinProbe(t *testing.T) {
	ctx := context.Background()
	store, e := state.Open(ctx, filepath.Join(t.TempDir(), "references.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	_, e = store.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('u','u','synthetic','U',0,'2026-01-01T00:00:00Z')`)
	if e != nil {
		t.Fatal(e)
	}
	authority := auth.New(store)
	token, _, e := authority.IssueAPIToken(ctx, "u", nil)
	if e != nil {
		t.Fatal(e)
	}
	credential, e := authority.Authenticate(ctx, token)
	if e != nil {
		t.Fatal(e)
	}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		a, e := authority.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if e != nil || a.EffectiveUser.ID != "u" {
			http.Error(w, "unauthorized", 401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/workspaces":
			io.WriteString(w, `[{"id":"`+sourceWS+`","name":"Source"},{"id":"`+otherWS+`","name":"Other"}]`)
		case "/api/v1/workspaces/" + sourceWS + "/connections":
			io.WriteString(w, `[{"id":"`+sourceConnection+`","name":"Shared database","workspace_id":"`+sourceWS+`"}]`)
		case "/api/v1/workspaces/" + otherWS + "/connections":
			io.WriteString(w, `[]`)
		case "/api/v1/issue/accounts":
			io.WriteString(w, `[{"id":"`+sourceConnection+`","label":"Fixture Jira"}]`)
		case "/api/v1/issue/" + sourceConnection + "/K-1/transitions":
			io.WriteString(w, `[{"id":31,"name":"Resolve","to_status":"Done"}]`)
		case "/api/v1/sessions/target":
			io.WriteString(w, `{"workspace_id":"`+otherWS+`"}`)
		case "/api/v1/sessions/no-workspace":
			io.WriteString(w, `{"id":"no-workspace"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	cache, e := selfcall.New(ctx, selfcall.Options{Store: store, Auth: authority})
	if e != nil {
		t.Fatal(e)
	}
	defer cache.Close()
	refs, e := agentrefs.NewService(agentrefs.Options{Cache: cache, Client: server.Client(), BaseURL: server.URL, Sessions: sessionsrepo.New(store)})
	if e != nil {
		t.Fatal(e)
	}
	resolver, e := NewReferenceResolver(refs)
	if e != nil {
		t.Fatal(e)
	}
	before := requests.Load()
	value, e := resolver.Fill(ctx, credential, "get_workflow", ordered(t, `{"workflow_id":"`+sourceConnection+`"}`), false)
	if e != nil || value != nil || requests.Load() != before {
		t.Fatal("plain ID invented directory request", e)
	}
	original := ordered(t, `{"connection_id":"Shared database","z_last":1}`)
	value, e = resolver.Fill(ctx, credential, "query_db_readonly", original, false)
	if e != nil {
		t.Fatal(e)
	}
	if field(value, "connection_id") != sourceConnection || field(value, "workspace_id") != sourceWS || field(original, "connection_id") != "Shared database" {
		t.Fatal("friendly reference ownership rewrite or clone lost")
	}
	raw, _ := orderedjson.Marshal(value)
	if string(raw) != `{"connection_id":"`+sourceConnection+`","z_last":1,"workspace_id":"`+sourceWS+`"}` {
		t.Fatal("ordered replacement/insertion changed", string(raw))
	}
	before = requests.Load()
	value, e = resolver.Fill(ctx, credential, "get_workflow", ordered(t, `{"workflow_id":"`+sourceConnection+`","page_id":" https://fixture.invalid/pages/123/title "}`), false)
	if e != nil || field(value, "page_id") != "123" || requests.Load() != before {
		t.Fatal("pure Confluence normalization performed a lookup", e)
	}
	value, e = resolver.Fill(ctx, credential, "get_session", ordered(t, `{"workspace_id":"spoofed","session_id":"`+sourceConnection+`","after":true}`), false)
	if e != nil || field(value, "workspace_id") != nil || requests.Load() != before {
		t.Fatal("plain read retained spoofed decision workspace or invented probe", e)
	}
	value, e = resolver.Fill(ctx, credential, "query_db_readonly", ordered(t, `{"workspace_id":"Source","connection_id":"`+sourceConnection+`"}`), false)
	if e != nil || field(value, "workspace_id") != sourceWS || field(value, "connection_id") != sourceConnection {
		t.Fatal("named workspace not resolved before scoped object", e)
	}
	value, e = resolver.Fill(ctx, credential, "transition_issue", ordered(t, `{"key":"K-1","transition_id":"done"}`), false)
	if e != nil || field(value, "account_id") != sourceConnection || field(value, "transition_id") != "31" {
		t.Fatal("sole account or status transition name failed", e)
	}
	// Explicit workspace and approval-gated bare IDs must be verified, too.
	value, e = resolver.Fill(ctx, credential, "query_db", ordered(t, `{"connection_id":"`+sourceConnection+`"}`), false)
	if e != nil || field(value, "workspace_id") != sourceWS {
		t.Fatal("dangerous ID inherited calling workspace", e)
	}
	pin := sourceWS
	credential.MCPScope = &auth.MCPScope{WorkspaceID: &pin}
	before = requests.Load()
	value, e = resolver.Fill(ctx, credential, "design_list", ordered(t, `{"z":1}`), false)
	if e != nil || field(value, "workspace_id") != sourceWS || requests.Load() != before {
		t.Fatal("source pin narrowing minted a lookup or lost pin", e)
	}
	value, e = resolver.Fill(ctx, credential, "get_session", ordered(t, `{"session_id":"target","workspace_id":"`+sourceWS+`"}`), false)
	if e != nil || field(value, "workspace_id") != otherWS {
		t.Fatal("pin echo not replaced with probed actual workspace", e)
	}
	if reason := outward.PinVerdict(*credential.MCPScope, "get_session", value); reason == nil {
		t.Fatal("cross-workspace probe would pass final pin")
	}
	value, e = resolver.Fill(ctx, credential, "get_session", ordered(t, `{"session_id":"no-workspace","workspace_id":"`+sourceWS+`"}`), false)
	if e != nil || field(value, "workspace_id") != nil {
		t.Fatal("missing probed workspace preserved caller claim", e)
	}
	value, e = resolver.Fill(ctx, credential, "get_session", ordered(t, `{"session_id":"missing","workspace_id":"`+sourceWS+`"}`), false)
	var failure core.Error
	if !errors.As(e, &failure) || failure.Kind != core.NotFound {
		t.Fatal("actual missing protocol route was hidden", e)
	}
}
