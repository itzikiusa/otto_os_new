package designassist

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/designhall"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

func privateDesign(t *testing.T) *designhall.Service {
	t.Helper()
	pool, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = pool.Close() })
	return designhall.NewService(designhall.NewStore(pool), t.TempDir(), nil)
}
func TestSourceFailedTurnRestorePreservesNewHumanSave(t *testing.T) {
	s := privateDesign(t)
	ctx := context.Background()
	base := []byte(`{"format":"mermaid","source":"graph TD; A-->B"}`)
	latest := []byte(`{"format":"mermaid","source":"graph TD; Human-->Save"}`)
	created, e := s.CreateArtifact(ctx, designhall.CreateInput{WorkspaceID: "w", Format: "otto-canvas", Title: "Recovery", Tags: []string{}, Meta: json.RawMessage(`{}`), Content: base, CreatedBy: "u", Author: designhall.UserAuthor("u"), Validate: true})
	if e != nil {
		t.Fatal(e)
	}
	a := created.Artifact
	_, e = s.CommitBytes(ctx, a, latest, designhall.SaveOptions{Base: a.HeadVersionID, Kind: "autosave", Author: designhall.UserAuthor("u"), Provenance: json.RawMessage(`{}`), Validate: true, Change: "content"})
	if e != nil {
		t.Fatal(e)
	}
	adapter, e := AdapterFor("otto-canvas", base)
	if e != nil {
		t.Fatal(e)
	}
	agent := filepath.Join(t.TempDir(), "canvas.mmd")
	work := s.WorkFile(a)
	if e = restoreDocument(ctx, s, a, adapter, work, agent); e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile(*work)
	if e != nil || string(b) != string(latest) {
		t.Fatal(string(b), e)
	}
	b, e = os.ReadFile(agent)
	if e != nil || string(b) != "graph TD; Human-->Save" {
		t.Fatal(string(b), e)
	}
}
func TestSourceOnlyPNGThumbnailsHandedToAgent(t *testing.T) {
	dir := t.TempDir()
	png, webp := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	if e := os.WriteFile(png, []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}, 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(webp, []byte("RIFFxWEBP"), 0600); e != nil {
		t.Fatal(e)
	}
	if !isPNGFile(png) || isPNGFile(webp) || isPNGFile(filepath.Join(dir, "missing")) || isPNGFile(dir) {
		t.Fatal("PNG signature/regular-file check")
	}
}
func TestMaterializeBacksUpDivergentWorkAndContextClearsOldOutput(t *testing.T) {
	dir := t.TempDir()
	work := filepath.Join(dir, "design.html")
	if e := os.WriteFile(work, []byte("uncommitted"), 0600); e != nil {
		t.Fatal(e)
	}
	a, e := AdapterFor("html", nil)
	if e != nil {
		t.Fatal(e)
	}
	agent, e := materialize(dir, a, &work, []byte("<p>base</p>"), "123456789ABC")
	if e != nil || agent != work {
		t.Fatal(agent, e)
	}
	b, e := os.ReadFile(filepath.Join(dir, "design.html.pre-assist-12345678.bak"))
	if e != nil || string(b) != "uncommitted" {
		t.Fatal(string(b), e)
	}
	for _, sub := range []string{"refs", "render"} {
		if e = os.MkdirAll(filepath.Join(dir, sub), 0700); e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(dir, sub, "old"), []byte("stale"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	for _, name := range []string{"findings.json", "provenance.json"} {
		if e = os.WriteFile(filepath.Join(dir, name), []byte("stale"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	if e = writeContext(dir, Assembled{Brief: BriefInput{Title: "New"}, RefFiles: []ReferenceFile{{Label: "R1", Body: []byte(`{"title":"Ref"}`)}}}); e != nil {
		t.Fatal(e)
	}
	for _, old := range []string{"findings.json", "provenance.json", "refs/old", "render/old"} {
		if _, e = os.Stat(filepath.Join(dir, old)); !os.IsNotExist(e) {
			t.Fatal(old, e)
		}
	}
	b, e = os.ReadFile(filepath.Join(dir, "refs/R1.json"))
	if e != nil || string(b) != `{"title":"Ref"}` {
		t.Fatal(string(b), e)
	}
	b, e = os.ReadFile(filepath.Join(dir, "CONTEXT.md"))
	if e != nil || string(b) != RenderBrief(BriefInput{Title: "New"}) {
		t.Fatal(string(b), e)
	}
}
