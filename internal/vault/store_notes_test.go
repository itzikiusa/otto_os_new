package vault

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
)

func prepared(path, title, body string, tags []string, links []OutgoingLink) PreparedNote {
	raw, _ := json.Marshal(tags)
	return PreparedNote{Row: NoteRow{Path: path, Title: title, FrontmatterJSON: "{}", TagsJSON: string(raw), AliasesJSON: "[]", HeadingsJSON: "[]", WordCount: 2, Size: int64(len(body)), MtimeNS: 50, Hash: "hash:" + body, HasFrontmatter: true, ContentIndexStatus: ContentFull}, Body: body, Links: links}
}
func TestAtomicNotePublicationLinksTagsIncomingAndRetryObligation(t *testing.T) {
	repo, s := storeFixture(t)
	ctx := context.Background()
	id, e := repo.CreateVault(ctx, "ws", "Index", t.TempDir(), false)
	if e != nil {
		t.Fatal(e)
	}
	dest := "dest.md"
	n := prepared("a.md", "A", "body", []string{"one", "two"}, []OutgoingLink{{RawTarget: "dest", DstPath: &dest, Kind: "wiki"}, {RawTarget: "ghost", Kind: "md"}})
	if e = repo.indexNote(ctx, id, n, nil, FtsRetry); e != nil {
		t.Fatal(e)
	}
	meta, e := repo.NoteMeta(ctx, id, "a.md")
	if e != nil || meta.Title != "A" || meta.Hash != "hash:body" || !reflect.DeepEqual(meta.Tags, []string{"one", "two"}) {
		t.Fatal(meta, e)
	}
	sigs, e := repo.NoteSigs(ctx, id)
	if e != nil || len(sigs) != 1 || sigs[0].MtimeNS != -1 {
		t.Fatal(sigs, e)
	}
	links, e := repo.Outgoing(ctx, id, "a.md")
	if e != nil || !reflect.DeepEqual(links, n.Links) {
		t.Fatal(links, e)
	}
	back, e := repo.BacklinksHashed(ctx, id, dest)
	if e != nil || len(back) != 1 || back[0].Path != "a.md" || back[0].Hash != "hash:body" {
		t.Fatal(back, e)
	}
	rows, e := repo.AllLinksFull(ctx, id)
	if e != nil || len(rows) != 2 {
		t.Fatal(rows, e)
	}
	if e = repo.updateLinkDestinations(ctx, id, []LinkDestination{{RowID: rows[1].RowID, Destination: &dest}}); e != nil {
		t.Fatal(e)
	}
	counts, e := repo.TagCounts(ctx, id)
	if e != nil || len(counts) != 2 || counts[0].Tag != "one" {
		t.Fatal(counts, e)
	}
	if _, e = s.Writer.ExecContext(ctx, "CREATE TRIGGER fail_vault_tag BEFORE INSERT ON vault_tags WHEN NEW.tag='fail' BEGIN SELECT RAISE(FAIL,'synthetic publication failure'); END"); e != nil {
		t.Fatal(e)
	}
	n2 := prepared("a.md", "Changed", "new", []string{"fail"}, nil)
	if e = repo.indexNote(ctx, id, n2, nil, FtsUnavailable); e == nil {
		t.Fatal("publication unexpectedly succeeded")
	}
	meta, e = repo.NoteMeta(ctx, id, "a.md")
	if e != nil || meta.Title != "A" {
		t.Fatal("source prior derived row lost", meta, e)
	}
	links, e = repo.Outgoing(ctx, id, "a.md")
	if e != nil || len(links) != 2 {
		t.Fatal(links, e)
	}
	if e = repo.RemoveNotesBatch(ctx, id, []string{"a.md"}); e != nil {
		t.Fatal(e)
	}
	st, e := repo.Status(ctx, id)
	if e != nil || st.Notes != 0 || st.Links != 0 || st.Tags != 0 {
		t.Fatal(st, e)
	}
}
func TestBatchPublicationRollsBackAndFilesUseActualSignatures(t *testing.T) {
	repo, s := storeFixture(t)
	ctx := context.Background()
	id, e := repo.CreateVault(ctx, "ws", "Batch", t.TempDir(), false)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Writer.ExecContext(ctx, "CREATE TRIGGER fail_vault_note BEFORE INSERT ON vault_notes WHEN NEW.path='bad.md' BEGIN SELECT RAISE(FAIL,'batch failure'); END"); e != nil {
		t.Fatal(e)
	}
	notes := []PreparedNote{prepared("good.md", "Good", "one", nil, nil), prepared("bad.md", "Bad", "two", nil, nil)}
	if e = repo.indexNotes(ctx, id, notes, FtsUnavailable); e == nil {
		t.Fatal("batch unexpectedly succeeded")
	}
	st, e := repo.Status(ctx, id)
	if e != nil || st.Notes != 0 {
		t.Fatal(st, e)
	}
	files := []Signature{}
	for i := 0; i < 805; i++ {
		files = append(files, Signature{Path: fmt.Sprintf("assets/%04d.png", i), Size: int64(i), MtimeNS: 7})
	}
	if e = repo.UpsertFilesBatch(ctx, id, files); e != nil {
		t.Fatal(e)
	}
	files[1].Size = 900
	if e = repo.UpsertFile(ctx, id, files[1].Path, 900, 8); e != nil {
		t.Fatal(e)
	}
	wanted := []string{files[0].Path, files[1].Path, "missing"}
	got, e := repo.SigsFor(ctx, id, wanted)
	if e != nil || len(got) != 2 || got[files[1].Path].Size != 900 {
		t.Fatal(got, e)
	}
	all, e := repo.FileSigs(ctx, id)
	if e != nil || len(all) != 805 {
		t.Fatal(len(all), e)
	}
	if e = repo.RemoveFilesBatch(ctx, id, []string{files[1].Path, files[3].Path}); e != nil {
		t.Fatal(e)
	}
	all, e = repo.FileSigs(ctx, id)
	if e != nil || len(all) != 803 {
		t.Fatal(len(all), e)
	}
}
func TestSourceMalformedDerivedMetadataFailsSoft(t *testing.T) {
	repo, s := storeFixture(t)
	ctx := context.Background()
	id, e := repo.CreateVault(ctx, "ws", "Broken index", t.TempDir(), false)
	if e != nil {
		t.Fatal(e)
	}
	n := prepared("broken.md", "Title", "body", nil, nil)
	if e = repo.indexNote(ctx, id, n, nil, FtsUnavailable); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Writer.ExecContext(ctx, "UPDATE vault_notes SET frontmatter_json='bad',tags_json='[\"ok\",3]',aliases_json='null',headings_json='[{\"level\":1}]',reserved=2,has_frontmatter=-1,parse_error=3 WHERE vault_id=?", id); e != nil {
		t.Fatal(e)
	}
	meta, e := repo.NoteMeta(ctx, id, n.Row.Path)
	if e != nil || string(meta.Frontmatter) != "null" || len(meta.Tags) != 0 || len(meta.Aliases) != 0 || len(meta.Headings) != 0 || !meta.Reserved || !meta.HasFrontmatter || !meta.ParseError {
		t.Fatal(meta, e)
	}
}

func TestSourceDerivedStringAndHeadingDecodingUsesSerdeTypes(t *testing.T) {
	repo, s := storeFixture(t)
	ctx := context.Background()
	id, e := repo.CreateVault(ctx, "w", "serde", t.TempDir(), false)
	if e != nil {
		t.Fatal(e)
	}
	n := prepared("serde.md", "serde", "body", nil, nil)
	if e = repo.indexNote(ctx, id, n, nil, FtsUnavailable); e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		tags, heads         string
		tagCount, headCount int
	}{{`["a",null]`, `[{"level":null,"text":"x","line":1}]`, 0, 0}, {`["a"]`, `[[1,"text",2]]`, 1, 1}, {`["a"]`, `[{"level":1,"level":2,"text":"x","line":1}]`, 1, 0}} {
		if _, e = s.Writer.ExecContext(ctx, "UPDATE vault_notes SET tags_json=?,headings_json=? WHERE vault_id=?", tc.tags, tc.heads, id); e != nil {
			t.Fatal(e)
		}
		meta, e := repo.NoteMeta(ctx, id, n.Row.Path)
		if e != nil || len(meta.Tags) != tc.tagCount || len(meta.Headings) != tc.headCount {
			t.Fatal(tc, meta, e)
		}
	}
}

func TestSourceDerivedFrontmatterMaterializesJSONValue(t *testing.T) {
	repo, s := storeFixture(t)
	ctx := context.Background()
	id, e := repo.CreateVault(ctx, "w", "value", t.TempDir(), false)
	if e != nil {
		t.Fatal(e)
	}
	n := prepared("v.md", "Value", "body", nil, nil)
	if e = repo.indexNote(ctx, id, n, nil, FtsUnavailable); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Writer.ExecContext(ctx, `UPDATE vault_notes SET frontmatter_json='{"z":1e0,"a":1,"a":2,"negative":-0}' WHERE vault_id=?`, id); e != nil {
		t.Fatal(e)
	}
	meta, e := repo.NoteMeta(ctx, id, n.Row.Path)
	if e != nil || string(meta.Frontmatter) != `{"a":2,"negative":-0.0,"z":1.0}` {
		t.Fatal(string(meta.Frontmatter), e)
	}
}

func TestSourceFileBatchOnlyTouchesListedVaultAndOddPaths(t *testing.T) {
	repo, _ := storeFixture(t)
	ctx := context.Background()
	files := []Signature{{"f0.bin", 0, 0}, {"f1.bin", 1, 10}, {"f2.bin", 2, 20}}
	if e := repo.UpsertFilesBatch(ctx, 1, files); e != nil {
		t.Fatal(e)
	}
	if e := repo.UpsertFilesBatch(ctx, 2, files[:1]); e != nil {
		t.Fatal(e)
	}
	if e := repo.UpsertFilesBatch(ctx, 1, []Signature{{"f0.bin", 7, 70}}); e != nil {
		t.Fatal(e)
	}
	if e := repo.RemoveFilesBatch(ctx, 1, []string{"f0.bin", "f2.bin", "it's\"odd"}); e != nil {
		t.Fatal(e)
	}
	got, e := repo.FileSigs(ctx, 1)
	if e != nil || len(got) != 1 || got[0].Path != "f1.bin" || got[0].Size != 1 || got[0].MtimeNS != 10 {
		t.Fatal(got, e)
	}
	other, e := repo.FileSigs(ctx, 2)
	if e != nil || len(other) != 1 {
		t.Fatal(other, e)
	}
	if e = repo.RemoveNotesBatch(ctx, 1, nil); e != nil {
		t.Fatal(e)
	}
}
