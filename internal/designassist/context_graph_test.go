package designassist

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/access"
	"otto/internal/core"
	"otto/internal/designhall"
	"otto/internal/identity"
	"strings"
	"testing"
)

func graphArtifact(t *testing.T, s *designhall.Service, ws, title, body string) designhall.SaveResult {
	t.Helper()
	r, e := s.CreateArtifact(context.Background(), designhall.CreateInput{WorkspaceID: ws, Format: "html", Title: title, Content: []byte(body), Meta: json.RawMessage(`{}`), Author: designhall.UserAuthor("u"), CreatedBy: "u", Validate: true})
	if e != nil {
		t.Fatal(e)
	}
	return r
}
func contextKind(t *testing.T, e error, k core.Kind) {
	t.Helper()
	var c core.Error
	if !errors.As(e, &c) || c.Kind != k {
		t.Fatalf("got%v want%v", e, k)
	}
}
func TestContextGraphActualReferencePrecedenceAndPrivacy(t *testing.T) {
	s := privateDesign(t)
	ctx := context.Background()
	pool := s.Store().Pool()
	for _, q := range []string{`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at)VALUES('u','u','fixture','User',0,'2026-01-01T00:00:00Z')`, `INSERT INTO workspaces(id,name,root_path,created_at)VALUES('w','W','/private/fixture','2026-01-01T00:00:00Z'),('hidden','Hidden','/private/hidden','2026-01-01T00:00:00Z')`, `INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('w','u','viewer')`} {
		if _, e := pool.Writer.ExecContext(ctx, q); e != nil {
			t.Fatal(e)
		}
	}
	a := graphArtifact(t, s, "w", "Target", "<p>base</p>")
	ref := graphArtifact(t, s, "w", "Reference", "<p>approved</p>")
	hidden := graphArtifact(t, s, "hidden", "Hidden secret", "<p>secret</p>")
	if _, e := s.Approve(ctx, ref.Artifact.ID, nil, designhall.UserAuthor("u")); e != nil {
		t.Fatal(e)
	}
	latest, e := s.CommitBytes(ctx, ref.Artifact, []byte("<p>latest</p>"), designhall.SaveOptions{Kind: "autosave", Author: designhall.UserAuthor("u"), Provenance: json.RawMessage(`{}`), Validate: true, Change: "content"})
	if e != nil {
		t.Fatal(e)
	}
	_, e = s.Store().InsertLink(ctx, designhall.NewLink{SrcArtifactID: a.Artifact.ID, DstKind: "artifact", DstID: ref.Artifact.ID, Rel: "references", Policy: "pinned", PinnedVersionID: &latest.Version.ID, Origin: "manual", Meta: json.RawMessage(`{}`), CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	_, e = s.Store().InsertLink(ctx, designhall.NewLink{SrcArtifactID: a.Artifact.ID, DstKind: "artifact", DstID: hidden.Artifact.ID, Rel: "references", Policy: "follow_latest", Origin: "manual", Meta: json.RawMessage(`{}`), CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	roles := access.NewRoleChecker(pool)
	u := identity.User{ID: "u"}
	g, e := assembleGraph(ctx, s, roles, u, a.Artifact, []string{ref.Artifact.ID}, "", nil, Refine)
	if e != nil || len(g.Offered) != 1 || g.Offered[0].VersionID == nil || *g.Offered[0].VersionID != ref.Version.ID || g.Offered[0].Source != "explicit" {
		t.Fatal(g, e)
	}
	if strings.Contains(RenderBrief(g.Brief), "Hidden secret") || strings.Contains(string(g.RefFiles[0].Body), "latest") {
		t.Fatal(g)
	}
	g, e = assembleGraph(ctx, s, roles, u, a.Artifact, nil, "", nil, Refine)
	if e != nil || len(g.Offered) != 1 || g.Offered[0].VersionID == nil || *g.Offered[0].VersionID != latest.Version.ID || g.Offered[0].Source != "link" {
		t.Fatal(g, e)
	}
	_, e = assembleGraph(ctx, s, roles, u, a.Artifact, []string{hidden.Artifact.ID}, "", nil, Refine)
	contextKind(t, e, core.Forbidden)
	_, e = assembleGraph(ctx, s, roles, u, a.Artifact, []string{ref.Artifact.ID + "@v9999"}, "", nil, Refine)
	contextKind(t, e, core.NotFound)
	_, e = assembleGraph(ctx, s, roles, u, a.Artifact, []string{"bad id"}, "", nil, Refine)
	contextKind(t, e, core.Invalid)
	_, e = assembleGraph(ctx, s, roles, u, a.Artifact, strings.Fields(strings.Repeat(ref.Artifact.ID+" ", 9)), "", nil, Refine)
	contextKind(t, e, core.Invalid)
}
