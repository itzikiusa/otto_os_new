package modelcatalog

import (
	"context"
	"os"
	"otto/internal/orderedjson"
	"otto/internal/state"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func fixture(t *testing.T, p string) string {
	t.Helper()
	v, e := os.ReadFile("testdata/" + p)
	if e != nil {
		t.Fatal(e)
	}
	return string(v)
}
func has(t *testing.T, ids []string, id string) {
	t.Helper()
	for _, s := range ids {
		if s == id {
			return
		}
	}
	t.Fatal("missing", id, ids)
}
func TestSourceClaudeSnapshot(t *testing.T) {
	ids := ExtractClaudeIDs(fixture(t, "claude_models.html"))
	for _, s := range []string{"claude-fable-5", "claude-opus-5", "claude-sonnet-5", "claude-haiku-4-5"} {
		has(t, ids, s)
	}
	for _, s := range ids {
		if strings.Contains(s, "system-card") || strings.HasSuffix(s, "-and") {
			t.Fatal(s)
		}
	}
}
func TestSourceCodexSnapshot(t *testing.T) {
	ids := ExtractCodexIDs(fixture(t, "codex_models.html"))
	for _, s := range []string{"gpt-5.3-codex", "gpt-5.4", "gpt-5.6-luna"} {
		has(t, ids, s)
	}
	for _, s := range ids {
		if strings.HasSuffix(s, ".jpg") || strings.HasSuffix(s, ".webp") {
			t.Fatal(s)
		}
	}
}
func TestSourceCodexRaw(t *testing.T) {
	got := ExtractCodexIDs(`see "gpt-5.4" and img gpt-5.4.jpg plus gpt-staging.com and gpt-5.5`)
	if !reflect.DeepEqual(got, []string{"gpt-5.4", "gpt-5.5"}) {
		t.Fatal(got)
	}
}
func TestSourceAGY(t *testing.T) {
	got := ParseAGYOutput(fixture(t, "agy_models.txt"))
	if len(got) == 0 {
		t.Fatal(got)
	}
	gemini, pro := false, false
	for _, p := range got {
		gemini = gemini || strings.HasPrefix(p.ID, "gemini-")
		if strings.Contains(p.ID, "pro") {
			pro = true
			if !strings.Contains(p.Label, " ") {
				t.Fatal(p)
			}
		}
	}
	if !gemini || !pro {
		t.Fatal(got)
	}
}
func TestSourceGemini(t *testing.T) {
	got := ExtractGeminiIDs(`<code>gemini-3.1-pro-high</code> and "gemini-3.7-flash-low" but not gemini-api`)
	if !reflect.DeepEqual(got, []string{"gemini-3.1-pro-high", "gemini-3.7-flash-low"}) {
		t.Fatal(got)
	}
}
func TestSourceModelsDev(t *testing.T) {
	v, e := orderedjson.Decode([]byte(fixture(t, "models_dev.json")))
	if e != nil {
		t.Fatal(e)
	}
	for _, p := range []struct{ name, prefix string }{{"claude", "claude-"}, {"agy", "gemini-"}} {
		got := ParseModelsDev(v, p.name)
		if len(got) == 0 {
			t.Fatal(p)
		}
		for _, m := range got {
			if !strings.HasPrefix(m.ID, p.prefix) {
				t.Fatal(m)
			}
		}
	}
	if len(ParseModelsDev(v, "unknown")) != 0 || len(ParseModelsDev(nil, "claude")) != 0 {
		t.Fatal("unknown or garbage accepted")
	}
}
func repo(t *testing.T) *Repository {
	t.Helper()
	s, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	return NewRepository(s)
}
func pairs(ids ...string) []Pair {
	out := []Pair{}
	for _, id := range ids {
		out = append(out, Pair{id, id})
	}
	return out
}
func TestSourceReplaceManualOrder(t *testing.T) {
	r := repo(t)
	c := context.Background()
	if e := r.AddManual(c, "claude", "my-alias", "My Alias", "hand-added"); e != nil {
		t.Fatal(e)
	}
	for _, v := range [][]Pair{pairs("claude-fable-5", "claude-opus-5"), pairs("claude-opus-5", "claude-sonnet-5")} {
		if e := r.UpsertBatch(c, "claude", "scrape", v); e != nil {
			t.Fatal(e)
		}
	}
	rows, e := r.ListFor(c, "claude")
	if e != nil {
		t.Fatal(e)
	}
	ids := []string{}
	for _, v := range rows {
		ids = append(ids, v.ModelID)
	}
	if !reflect.DeepEqual(ids, []string{"my-alias", "claude-opus-5", "claude-sonnet-5"}) || rows[0].Source != "manual" {
		t.Fatal(rows)
	}
}
func TestSourceManualShadows(t *testing.T) {
	r := repo(t)
	c := context.Background()
	if e := r.AddManual(c, "codex", "gpt-5.4", "my gpt", "pinned label"); e != nil {
		t.Fatal(e)
	}
	if e := r.UpsertBatch(c, "codex", "scrape", pairs("gpt-5.4", "gpt-5.5")); e != nil {
		t.Fatal(e)
	}
	rows, e := r.ListFor(c, "codex")
	if e != nil || len(rows) != 2 || rows[0].ModelID != "gpt-5.4" || rows[0].Source != "manual" || rows[0].Label != "my gpt" {
		t.Fatal(rows, e)
	}
}
func TestSourceEmptyKeepsLastGood(t *testing.T) {
	r := repo(t)
	c := context.Background()
	if e := r.UpsertBatch(c, "agy", "cli", pairs("gemini-3.1-pro-high")); e != nil {
		t.Fatal(e)
	}
	if e := r.UpsertBatch(c, "agy", "cli", nil); e == nil {
		t.Fatal("empty accepted")
	}
	rows, e := r.ListFor(c, "agy")
	if e != nil || len(rows) != 1 {
		t.Fatal(rows, e)
	}
}
func TestSourceDeleteListAll(t *testing.T) {
	r := repo(t)
	c := context.Background()
	for _, v := range []struct{ p, s, id string }{{"claude", "scrape", "claude-fable-5"}, {"agy", "cli", "gemini-3.1-pro-high"}} {
		if e := r.UpsertBatch(c, v.p, v.s, pairs(v.id)); e != nil {
			t.Fatal(e)
		}
	}
	if e := r.Delete(c, "claude", "claude-fable-5"); e != nil {
		t.Fatal(e)
	}
	rows, e := r.ListAll(c)
	if e != nil || len(rows) != 1 || rows[0].Provider != "agy" {
		t.Fatal(rows, e)
	}
}

func TestRepositoryFailedReplacementRollsBackWithSourceInsertContext(t *testing.T) {
	r := repo(t)
	ctx := context.Background()
	if e := r.UpsertBatch(ctx, "claude", "scrape", pairs("last-good")); e != nil {
		t.Fatal(e)
	}
	if _, e := r.store.Writer.Exec(`CREATE TRIGGER private_catalog_insert_failure BEFORE INSERT ON provider_models WHEN NEW.model_id='private-bad' BEGIN SELECT RAISE(ABORT,'private catalog failure');END`); e != nil {
		t.Fatal(e)
	}
	e := r.UpsertBatch(ctx, "claude", "scrape", pairs("private-first", "private-bad"))
	if e == nil || !strings.Contains(e.Error(), "insert model:") || strings.Contains(e.Error(), "models upsert:") {
		t.Fatal("source insert failure context changed", e)
	}
	rows, e := r.ListFor(ctx, "claude")
	if e != nil || len(rows) != 1 || rows[0].ModelID != "last-good" {
		t.Fatal("failed source replacement was not atomic", rows, e)
	}
}
