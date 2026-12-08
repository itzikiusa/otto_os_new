package designhall

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"testing"

	"otto/internal/core"
)

func TestDAOSourceDebugErrorsUseRustStringRepresentation(t *testing.T) {
	_, s := privateStore(t)
	ctx := context.Background()
	_, err := ParseCursor("oops\x00")
	var ce core.Error
	if !errors.As(err, &ce) || ce.Detail != `bad cursor "oops\0" (expected <updated_at>|<id>)` {
		t.Errorf("source Debug cursor error: %v", err)
	}
	a := sourceArtifact("A", "w")
	a.SourceKind = str("<canvas>")
	a.SourceID = str("sc\x00")
	insert(t, s, a)
	a.ID = "B"
	err = s.InsertArtifact(ctx, a)
	if !errors.As(err, &ce) || ce.Detail != `a design artifact already mirrors Some("<canvas>") Some("sc\0")` {
		t.Errorf("source Debug import key: %v", err)
	}
}

func TestDAOProjectMetadataFiltersAndVersionRollbackUseActualSQL(t *testing.T) {
	pool, s := privateStore(t)
	ctx := context.Background()
	p, e := s.CreateProject(ctx, NewProject{WorkspaceID: "w1", Name: "Project", Meta: json.RawMessage(`{}`), CreatedBy: "u1"})
	if e != nil {
		t.Fatal(e)
	}
	a := sourceArtifact("A", "w1")
	a.ProjectID = &p.ID
	insert(t, s, a)
	archived := sourceArtifact("B", "w1")
	archived.ProjectID = &p.ID
	archived.Status = "archived"
	insert(t, s, archived)
	insert(t, s, sourceArtifact("C", "w2"))
	got, e := s.GetProject(ctx, p.ID)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, got.ArtifactCount, int64(1))
	got.Name = "Renamed"
	got.WorkspaceID = "ignored"
	got.CreatedBy = "ignored"
	got.Archived = true
	got.Meta = json.RawMessage(`[1]`)
	written, e := s.WriteProject(ctx, *got)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, written.Name, "Renamed")
	eq(t, written.WorkspaceID, "w1")
	eq(t, written.CreatedBy, "u1")
	eq(t, string(written.Meta), "[1]")
	projects, e := s.ListProjects(ctx, nil, false)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, len(projects), 0)
	ws := []string{"w1"}
	projects, e = s.ListProjects(ctx, &ws, true)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, len(projects), 1)
	none := []string{}
	projects, e = s.ListProjects(ctx, &none, true)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, len(projects), 0)
	known, e := s.KnownWorkspaces(ctx)
	if e != nil {
		t.Fatal(e)
	}
	sort.Strings(known)
	eq(t, known, []string{"w1", "w2"})
	ids, e := s.AllArtifactIDs(ctx)
	if e != nil {
		t.Fatal(e)
	}
	sort.Strings(ids)
	eq(t, ids, []string{"A", "B", "C"})
	rows, e := s.ListArtifacts(ctx, ArtifactFilter{Workspaces: &ws, ProjectID: &p.ID, Studio: str("frames"), Format: str("html"), AuthorKind: str("user")})
	if e != nil {
		t.Fatal(e)
	}
	eq(t, len(rows), 1)
	eq(t, rows[0].ID, "A")
	rows, e = s.ListArtifacts(ctx, ArtifactFilter{Status: str("archived")})
	if e != nil {
		t.Fatal(e)
	}
	eq(t, len(rows), 1)
	eq(t, rows[0].ID, "B")
	base := commit(t, s, sourceVersion("A", "base"), str(""))
	before := required(t, s, "A")
	execFixture(t, pool, `CREATE TRIGGER reject_design_version BEFORE INSERT ON design_versions WHEN NEW.blob_sha256='reject' BEGIN SELECT RAISE(ABORT,'fixture insert rejected');END`)
	_, e = s.CommitVersion(ctx, sourceVersion("A", "reject"), &base.ID)
	errKind(t, e, core.Internal)
	after := required(t, s, "A")
	eq(t, after.HeadVersionID, before.HeadVersionID)
	eq(t, after.UpdatedAt, before.UpdatedAt)
	versions, e := s.ListVersions(ctx, "A", nil, 0, 0)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, len(versions), 1)
	other := commit(t, s, sourceVersion("C", "other"), str(""))
	errKind(t, s.SetApproved(ctx, "A", other.ID, "approved"), core.Conflict)
	bad := sourceVersion("A", "side")
	errKind(t, func() error { _, e := s.InsertSideVersion(ctx, bad, nil); return e }(), core.Invalid)
	missing, e := s.GetVersion(ctx, "missing")
	if e != nil {
		t.Fatal(e)
	}
	eq(t, missing == nil, true)
}
