//go:build sqlite_fts5

package designhall

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestServiceRealExtractionAndMetadataRefreshUseActualFTS(t *testing.T) {
	s, _ := privateService(t)
	ctx := context.Background()
	if !s.Store().EnsureFTS(ctx) {
		t.Fatal("actual FTS5 required")
	}
	body := []byte(`<html><script>privateHiddenScript</script><h1>Constellation signal</h1></html>`)
	r := createContent(t, s, "html", "Search artifact", body)
	stored := s.Store().FTSBody(ctx, r.Artifact.ID)
	if stored == nil || !strings.Contains(*stored, "Constellation signal") || strings.Contains(*stored, "privateHiddenScript") {
		t.Fatal(stored)
	}
	rows, e := s.Store().Search(ctx, "Constellation", ArtifactFilter{})
	if e != nil || len(rows) != 1 || rows[0].Artifact.ID != r.Artifact.ID {
		t.Fatal(rows, e)
	}
	path := s.WorkFile(r.Artifact)
	if path == nil {
		t.Fatal("work")
	}
	head := required(t, s.Store(), r.Artifact.ID)
	head.Title = "Renamed"
	s.RefreshSearchMeta(ctx, head)
	stored = s.Store().FTSBody(ctx, r.Artifact.ID)
	if stored == nil || !strings.Contains(*stored, "Constellation signal") {
		t.Fatal(stored)
	}
}

// Source service.rs::big_saves_index_and_meta_updates_reuse_the_indexed_body.
func TestServiceBigSaveMetadataReusesIndexedBodyAfterBlobStoreRemoval(t *testing.T) {
	s, _ := privateService(t)
	ctx := context.Background()
	if !s.Store().EnsureFTS(ctx) {
		t.Fatal("actual FTS5 required")
	}
	body := "<h1>zebracorn</h1>" + strings.Repeat("<p>filler text for a big frame</p>", 12000)
	if len(body) < 256*1024 {
		t.Fatal("fixture too small")
	}
	r := createContent(t, s, "html", "Big frame", []byte(body))
	rows, e := s.Store().Search(ctx, "zebracorn", ArtifactFilter{})
	if e != nil || len(rows) != 1 {
		t.Fatal(rows, e)
	}
	_, bytes, e := s.HeadContent(ctx, r.Artifact)
	if e != nil || string(bytes) != body {
		t.Fatal("blob not stored under its hash", e)
	}
	if e = os.RemoveAll(s.Blobs().Root()); e != nil {
		t.Fatal(e)
	}
	if _, e = s.UpdateMeta(ctx, r.Artifact.ID, UpdateArtifactInput{Title: str("Renamed quokka")}, UserAuthor("u1")); e != nil {
		t.Fatal(e)
	}
	for _, query := range []string{"quokka", "zebracorn"} {
		rows, e = s.Store().Search(ctx, query, ArtifactFilter{})
		if e != nil || len(rows) != 1 {
			t.Fatal(query, rows, e)
		}
	}
}
