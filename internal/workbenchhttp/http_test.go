package workbenchhttp

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/state"
	"otto/internal/workbench"
	"path/filepath"
	"strings"
	"testing"
)

type fixture struct {
	h      *Handler
	s      *state.Store
	repo   *workbench.Repository
	bus    *events.Bus
	tokens map[string]string
}

func privateFixture(t *testing.T) fixture {
	t.Helper()
	s, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "private.sqlite"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	for _, q := range []string{`INSERT INTO users(id,username,password_hash,created_at)VALUES('alice','alice','','2026-10-01T00:00:00Z'),('bob','bob','','2026-10-01T00:00:00Z'),('viewer','viewer','','2026-10-01T00:00:00Z'),('root','root','','2026-10-01T00:00:00Z')`, `UPDATE users SET is_root=1 WHERE id='root'`, `INSERT INTO workspaces(id,name,root_path,created_at)VALUES('ws','ws','/private','2026-10-01T00:00:00Z'),('other','other','/private','2026-10-01T00:00:00Z')`, `INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('ws','alice','editor'),('other','alice','editor'),('ws','bob','editor'),('ws','viewer','viewer')`} {
		if _, e = s.Writer.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	credentials := auth.New(s)
	tokens := map[string]string{}
	for _, id := range []string{"alice", "bob", "viewer", "root"} {
		tokens[id], e = credentials.Issue(context.Background(), id)
		if e != nil {
			t.Fatal(e)
		}
	}
	bus, e := events.NewBus(1024)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	repo := workbench.New(s)
	h, e := New(Options{Repository: repo, Store: s, Events: bus, Resolve: func(r *http.Request) (auth.Context, error) {
		return credentials.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}, Guard: func(r *http.Request, a auth.Context, p string) error {
		if r.Header.Get("X-Test-Host-Deny") == "yes" {
			return core.Error{Kind: core.Forbidden, Detail: "host denied"}
		}
		return nil
	}})
	if e != nil {
		t.Fatal(e)
	}
	return fixture{h, s, repo, bus, tokens}
}
func (f fixture) req(t *testing.T, who, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if who != "" {
		r.Header.Set("Authorization", "Bearer "+f.tokens[who])
	}
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}

const base = "/api/v1/workspaces/ws/workbench"

func decode[T any](t *testing.T, w *httptest.ResponseRecorder, status int) T {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status %d want%d: %s", w.Code, status, w.Body.String())
	}
	var v T
	if e := json.Unmarshal(w.Body.Bytes(), &v); e != nil {
		t.Fatal(e, w.Body.String())
	}
	return v
}
func TestSourceHTTPDocumentHistoryAndOwnership(t *testing.T) {
	f := privateFixture(t)
	sub := f.bus.Subscribe()
	defer sub.Close()
	d := decode[workbench.DocFull](t, f.req(t, "alice", "POST", base+"/docs", `{"name":"note.sql","content":"a\nb"}`), 201)
	if d.Rev != 1 || d.Content != "a\nb" {
		t.Fatal(d)
	}
	ev, e := sub.TryRecv()
	if e != nil || ev.TypeName() != "workbench_doc_changed" {
		t.Fatal(ev, e)
	}
	p := base + "/docs/" + d.ID
	for _, who := range []string{"bob", "root"} {
		if w := f.req(t, who, "GET", p, ""); w.Code != 404 {
			t.Fatal(who, w.Code)
		}
	}
	u := decode[workbench.Doc](t, f.req(t, "alice", "PATCH", p, `{"content":"a\nc","client_id":"window"}`), 200)
	if u.Rev != 2 {
		t.Fatal(u)
	}
	ev, e = sub.TryRecv()
	changed, ok := ev.(events.WorkbenchDocChanged)
	if e != nil || !ok || changed.ClientID == nil || *changed.ClientID != "window" || changed.Action != "updated" {
		t.Fatal(ev, e)
	}
	f.req(t, "alice", "PATCH", p, `{"content":"a\nd"}`)
	rs := decode[[]workbench.Revision](t, f.req(t, "alice", "GET", p+"/revisions", ""), 200)
	if len(rs) != 2 || rs[0].Saves != 2 {
		t.Fatal(rs)
	}
	f.req(t, "alice", "PATCH", p, `{"content":"a\nd","checkpoint":true}`)
	rs = decode[[]workbench.Revision](t, f.req(t, "alice", "GET", p+"/revisions", ""), 200)
	if len(rs) != 2 || rs[0].Kind != "checkpoint" {
		t.Fatal(rs)
	}
	diff := decode[workbench.Diff](t, f.req(t, "alice", "GET", p+"/diff?from=1&to=current", ""), 200)
	if diff.Added != 1 || diff.Removed != 1 {
		t.Fatal(diff)
	}
	old := decode[workbench.RevisionDetail](t, f.req(t, "alice", "GET", p+"/revisions/1", ""), 200)
	if old.Content != "a\nb" {
		t.Fatal(old)
	}
	r := decode[workbench.DocFull](t, f.req(t, "alice", "POST", p+"/revisions/1/restore", ""), 200)
	if r.Rev != 3 || r.Content != old.Content {
		t.Fatal(r)
	}
	if w := f.req(t, "alice", "DELETE", p+"?permanent=true", ""); w.Code != 409 {
		t.Fatal(w.Code)
	}
	trash := decode[workbench.Doc](t, f.req(t, "alice", "DELETE", p, ""), 200)
	if trash.DeletedAt == nil {
		t.Fatal(trash)
	}
	if ds := decode[[]workbench.Doc](t, f.req(t, "alice", "GET", base+"/docs?trash=true", ""), 200); len(ds) != 1 {
		t.Fatal(ds)
	}
	f.req(t, "alice", "POST", p+"/restore", "")
	if ds := decode[[]workbench.Doc](t, f.req(t, "alice", "GET", base+"/docs", ""), 200); len(ds) != 1 {
		t.Fatal(ds)
	}
	f.req(t, "alice", "DELETE", p, "")
	if w := f.req(t, "alice", "DELETE", p+"?permanent=true", ""); w.Code != 204 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestSourceHTTPAuthAndExtractionBoundaries(t *testing.T) {
	f := privateFixture(t)
	for _, c := range []struct {
		who, m, p, b string
		status       int
	}{{"", "GET", base + "/docs", "", 401}, {"viewer", "POST", base + "/docs", `{"name":"x"}`, 403}, {"viewer", "POST", base + "/docs", `{"name":1}`, 422}, {"alice", "POST", base + "/docs", `{"name":"x","name":"y"}`, 422}, {"alice", "GET", base + "/docs?trash=1", "", 400}, {"alice", "GET", base + "/docs?trash=true&trash=false", "", 400}, {"alice", "GET", base + "/docs/x/diff", "", 400}, {"alice", "GET", base + "/docs/x/revisions?limit=9223372036854775808", "", 400}, {"alice", "GET", base + "/docs/x/revisions/nope", "", 400}, {"alice", "PUT", base + "/docs", "", 405}, {"bob", "GET", "/api/v1/workspaces/other/workbench/docs", "", 403}} {
		w := f.req(t, c.who, c.m, c.p, c.b)
		if w.Code != c.status {
			t.Fatalf("%+v: %d %s", c, w.Code, w.Body.String())
		}
	}
	if w := f.req(t, "alice", "HEAD", base+"/docs", ""); w.Code != 200 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, e := New(Options{}); e == nil {
		t.Fatal("accepted missing actual dependencies")
	}
}
func TestSourceHTTPGlobalScopeAndOwnerAssets(t *testing.T) {
	f := privateFixture(t)
	d := decode[workbench.DocFull](t, f.req(t, "alice", "POST", base+"/docs", `{"name":"global","scope":"global"}`), 201)
	other := "/api/v1/workspaces/other/workbench"
	if ds := decode[[]workbench.Doc](t, f.req(t, "alice", "GET", other+"/docs", ""), 200); len(ds) != 1 {
		t.Fatal(ds)
	}
	adopt := decode[workbench.Doc](t, f.req(t, "alice", "PATCH", other+"/docs/"+d.ID, `{"scope":"workspace"}`), 200)
	if adopt.WorkspaceID != "other" {
		t.Fatal(adopt)
	}
	r := httptest.NewRequest("POST", base+"/assets", strings.NewReader("<svg/>"))
	r.Header.Set("Content-Type", "IMAGE/SVG+XML")
	r.Header.Set("Authorization", "Bearer "+f.tokens["alice"])
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	a := decode[workbench.Asset](t, w, 201)
	w = f.req(t, "alice", "GET", other+"/assets/"+a.ID, "")
	if w.Code != 200 || w.Body.String() != "<svg/>" || w.Header().Get("Content-Security-Policy") != "sandbox" || w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Cache-Control") != "private, max-age=31536000, immutable" {
		t.Fatal(w.Code, w.Header(), w.Body.String())
	}
	if w = f.req(t, "bob", "GET", base+"/assets/"+a.ID, ""); w.Code != 404 {
		t.Fatal(w.Code)
	}
	if w = f.req(t, "alice", "POST", base+"/assets", "<html>evil"); w.Code != 400 {
		t.Fatal(w.Code)
	}
}
func TestSourceImageSniffVectors(t *testing.T) {
	for _, c := range []struct{ b, d, w string }{{"\x89PNG\r\n\x1a\nxx", "", "image/png"}, {"\xff\xd8\xff\xe0", "", "image/jpeg"}, {"GIF89a..", "", "image/gif"}, {"GIF87a..", "", "image/gif"}, {"RIFF\x00\x00\x00\x00WEBPVP8 ", "", "image/webp"}, {"<svg/>", "image/svg+xml", "image/svg+xml"}, {"<svg/>", "text/plain", ""}, {"<html><script>", "image/png", ""}} {
		if got := sniffImage([]byte(c.b), c.d); got != c.w {
			t.Fatalf("%q got %s want%s", c.b, got, c.w)
		}
	}
}

func manyRevisions(t *testing.T, count int64) (fixture, string) {
	t.Helper()
	f := privateFixture(t)
	d := decode[workbench.DocFull](t, f.req(t, "alice", "POST", base+"/docs", `{"name":"many","content":"original content"}`), 201)
	e := f.s.WithWrite(context.Background(), func(tx *sql.Tx) error {
		for seq := int64(2); seq <= count; seq++ {
			_, e := tx.Exec(`INSERT INTO workbench_revisions(doc_id,seq,kind,content_hash,size,created_at,updated_at,saves)SELECT doc_id,?,'checkpoint',content_hash,size,created_at,updated_at,1 FROM workbench_revisions WHERE doc_id=? AND seq=1`, seq, d.ID)
			if e != nil {
				return e
			}
		}
		_, e := tx.Exec(`UPDATE workbench_docs SET rev=? WHERE id=?`, count, d.ID)
		return e
	})
	if e != nil {
		t.Fatal(e)
	}
	return f, d.ID
}
func TestSourceHTTPExclusiveCursorSurvivesNewHeadAndRestoresOldest(t *testing.T) {
	f, id := manyRevisions(t, 205)
	p := base + "/docs/" + id
	uri := p + "/revisions"
	first := decode[[]workbench.Revision](t, f.req(t, "alice", "GET", uri+"?limit=7&before_seq=206", ""), 200)
	if len(first) != 7 || first[0].Seq != 205 || first[6].Seq != 199 {
		t.Fatal(first)
	}
	u := decode[workbench.Doc](t, f.req(t, "alice", "PATCH", p, `{"content":"new head","checkpoint":true}`), 200)
	if u.Rev != 206 {
		t.Fatal(u)
	}
	next := decode[[]workbench.Revision](t, f.req(t, "alice", "GET", uri+"?limit=7&before_seq=199", ""), 200)
	if len(next) != 7 || next[0].Seq != 198 || next[6].Seq != 192 {
		t.Fatal(next)
	}
	old := decode[[]workbench.Revision](t, f.req(t, "alice", "GET", uri+"?limit=7&before_seq=2", ""), 200)
	if len(old) != 1 || old[0].Seq != 1 {
		t.Fatal(old)
	}
	empty := decode[[]workbench.Revision](t, f.req(t, "alice", "GET", uri+"?limit=7&before_seq=1", ""), 200)
	if len(empty) != 0 {
		t.Fatal(empty)
	}
	detail := decode[workbench.RevisionDetail](t, f.req(t, "alice", "GET", uri+"/1", ""), 200)
	if detail.Content != "original content" {
		t.Fatal(detail)
	}
	if w := f.req(t, "alice", "GET", p+"/diff?from=1&to=206", ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	restored := decode[workbench.DocFull](t, f.req(t, "alice", "POST", uri+"/1/restore", `{}`), 200)
	if restored.Rev != 207 || restored.Content != "original content" {
		t.Fatal(restored)
	}
	var n int
	if e := f.s.Reader.QueryRow(`SELECT COUNT(*) FROM workbench_revisions WHERE doc_id=?`, id).Scan(&n); e != nil || n != 207 {
		t.Fatal(n, e)
	}
}
func TestSourceHTTPHistoryBoundedAtFiftyThousand(t *testing.T) {
	if testing.Short() {
		t.Skip("source ignored lifetime scale gate: enable without -short")
	}
	f, id := manyRevisions(t, 50000)
	uri := base + "/docs/" + id + "/revisions"
	page := f.req(t, "alice", "GET", uri, "")
	rows := decode[[]workbench.Revision](t, page, 200)
	if len(rows) != 100 || rows[0].Seq != 50000 || rows[99].Seq != 49901 || page.Body.Len() >= 100*512 {
		t.Fatal(len(rows), page.Body.Len())
	}
	rows = decode[[]workbench.Revision](t, f.req(t, "alice", "GET", uri+"?limit=999999", ""), 200)
	if len(rows) != 200 {
		t.Fatal(len(rows))
	}
	var n int
	if e := f.s.Reader.QueryRow(`SELECT COUNT(*) FROM workbench_revisions WHERE doc_id=?`, id).Scan(&n); e != nil || n != 50000 {
		t.Fatal(n, e)
	}
}
func TestSourceHTTPImageAllFormatsDedupeAndMalformedSVGPrefix(t *testing.T) {
	f := privateFixture(t)
	for i, c := range []struct{ body, mime string }{{"\x89PNG\r\n\x1a\nxx", "image/png"}, {"\xff\xd8\xff", "image/jpeg"}, {"GIF89a..", "image/gif"}, {"RIFF\x00\x00\x00\x00WEBPVP8 ", "image/webp"}} {
		request := func() *httptest.ResponseRecorder {
			r := httptest.NewRequest("POST", base+"/assets", strings.NewReader(c.body))
			r.Header.Set("Authorization", "Bearer "+f.tokens["alice"])
			w := httptest.NewRecorder()
			f.h.ServeHTTP(w, r)
			return w
		}
		a := decode[workbench.Asset](t, request(), 201)
		b := decode[workbench.Asset](t, request(), 201)
		if a.ID != b.ID || a.Mime != c.mime || a.Size != int64(len(c.body)) {
			t.Fatal(i, a, b)
		}
		w := f.req(t, "alice", "GET", base+"/assets/"+a.ID, "")
		if w.Code != 200 || w.Body.String() != c.body || w.Header().Get("Content-Type") != c.mime {
			t.Fatal(fmt.Sprint(w))
		}
	}
	prefix := "<svg>" + strings.Repeat(" ", 4090) + "é"
	if sniffImage([]byte(prefix), "image/svg+xml") != "" {
		t.Fatal("split UTF8 accepted")
	}
}

func TestSourceHTTPPositionalDefaultFieldsAndLiteralUnicodeWire(t *testing.T) {
	f := privateFixture(t)
	w := f.req(t, "alice", "POST", base+"/docs", `["minimal"]`)
	d := decode[workbench.DocFull](t, w, 201)
	if d.Name != "minimal" || d.Language != "auto" || d.Content != "" {
		t.Fatal(d)
	}
	w = f.req(t, "alice", "PATCH", base+"/docs/"+d.ID, `[]`)
	decode[workbench.Doc](t, w, 200)
	w = f.req(t, "alice", "POST", base+"/docs", `{"name":"<>&\u2028\u2029","tags":["<>&\u2028\u2029"]}`)
	unicodeDoc := decode[workbench.DocFull](t, w, 201)
	if strings.Contains(w.Body.String(), `\u2028`) || strings.Contains(w.Body.String(), `\u2029`) || strings.Contains(w.Body.String(), `\u003c`) {
		t.Fatal(w.Body.String())
	}
	var tags string
	if e := f.s.Reader.QueryRow(`SELECT tags_json FROM workbench_docs WHERE id=?`, unicodeDoc.ID).Scan(&tags); e != nil || strings.Contains(tags, `\u2028`) {
		t.Fatal(tags, e)
	}
}
func TestSourceHTTPCompleteHistoryContractPredicates(t *testing.T) {
	f := privateFixture(t)
	d := decode[workbench.DocFull](t, f.req(t, "alice", "POST", base+"/docs", `{"name":"notes.txt","language":"txt","content":"a\n"}`), 201)
	p := base + "/docs/" + d.ID
	if v := decode[workbench.DocFull](t, f.req(t, "alice", "GET", p, ""), 200); v.Content != "a\n" {
		t.Fatal(v)
	}
	for _, c := range []string{"b\n", "c\n"} {
		raw, _ := json.Marshal(map[string]any{"content": c})
		v := decode[workbench.Doc](t, f.req(t, "alice", "PATCH", p, string(raw)), 200)
		if v.Rev != 2 {
			t.Fatal(v)
		}
	}
	rs := decode[[]workbench.Revision](t, f.req(t, "alice", "GET", p+"/revisions", ""), 200)
	if len(rs) != 2 || rs[0].Seq != 2 || rs[0].Kind != "auto" || rs[0].Saves != 2 {
		t.Fatal(rs)
	}
	decode[workbench.Doc](t, f.req(t, "alice", "PATCH", p, `{"content":"c\n","checkpoint":true}`), 200)
	rs = decode[[]workbench.Revision](t, f.req(t, "alice", "GET", p+"/revisions", ""), 200)
	if len(rs) != 2 || rs[0].Kind != "checkpoint" {
		t.Fatal(rs)
	}
	v := decode[workbench.Doc](t, f.req(t, "alice", "PATCH", p, `{"content":"d\n"}`), 200)
	if v.Rev != 3 {
		t.Fatal(v)
	}
	rs = decode[[]workbench.Revision](t, f.req(t, "alice", "GET", p+"/revisions", ""), 200)
	if len(rs) != 3 || rs[0].Seq != 3 || rs[1].Seq != 2 || rs[2].Seq != 1 || rs[2].Kind != "create" {
		t.Fatal(rs)
	}
	old := decode[workbench.RevisionDetail](t, f.req(t, "alice", "GET", p+"/revisions/2", ""), 200)
	if old.Content != "c\n" {
		t.Fatal(old)
	}
	if w := f.req(t, "alice", "GET", p+"/revisions/99", ""); w.Code != 404 {
		t.Fatal(w.Code)
	}
	diff := decode[workbench.Diff](t, f.req(t, "alice", "GET", p+"/diff?from=1", ""), 200)
	if diff.Added != 1 || diff.Removed != 1 {
		t.Fatal(diff)
	}
	del, add := false, false
	for _, l := range diff.Lines {
		del = del || l.Op == "del" && l.Text == "a"
		add = add || l.Op == "add" && l.Text == "d"
	}
	if !del || !add {
		t.Fatal(diff)
	}
	diff = decode[workbench.Diff](t, f.req(t, "alice", "GET", p+"/diff?from=2&to=3", ""), 200)
	if diff.To == nil || *diff.To != 3 {
		t.Fatal(diff)
	}
	rest := decode[workbench.DocFull](t, f.req(t, "alice", "POST", p+"/revisions/1/restore", `{}`), 200)
	if rest.Rev != 4 || rest.Content != "a\n" {
		t.Fatal(rest)
	}
	rs = decode[[]workbench.Revision](t, f.req(t, "alice", "GET", p+"/revisions", ""), 200)
	if len(rs) != 4 || rs[0].Kind != "restore" || rs[0].RestoredFrom == nil || *rs[0].RestoredFrom != 1 {
		t.Fatal(rs)
	}
	if doc := decode[workbench.DocFull](t, f.req(t, "alice", "GET", p, ""), 200); doc.Content != "a\n" {
		t.Fatal(doc)
	}
	for _, method := range []string{"GET", "PATCH", "DELETE"} {
		body := ""
		if method == "PATCH" {
			body = `{"content":"x"}`
		}
		if w := f.req(t, "bob", method, p, body); w.Code != 404 {
			t.Fatal(method, w.Code)
		}
	}
	if w := f.req(t, "bob", "GET", p+"/revisions", ""); w.Code != 404 {
		t.Fatal(w.Code)
	}
	if docs := decode[[]workbench.Doc](t, f.req(t, "bob", "GET", base+"/docs", ""), 200); len(docs) != 0 {
		t.Fatal(docs)
	}
}
