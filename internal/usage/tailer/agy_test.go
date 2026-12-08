package tailer

import (
	"context"
	"database/sql"
	_ "github.com/mattn/go-sqlite3"
	"math"
	"os"
	"otto/internal/usage/pricing"
	"path/filepath"
	"testing"
)

func varint(n uint64) []byte {
	var b []byte
	for n >= 128 {
		b = append(b, byte(n&127)|128)
		n >>= 7
	}
	return append(b, byte(n))
}
func number(field, n uint64) []byte { return append(varint(field<<3), varint(n)...) }
func message(field uint64, b []byte) []byte {
	out := append(varint(field<<3|2), varint(uint64(len(b)))...)
	return append(out, b...)
}
func agyStep(output uint64) []byte {
	tokens := append(number(1, 1418), number(2, 100)...)
	tokens = append(tokens, number(3, output)...)
	tokens = append(tokens, number(5, 400)...)
	return append(message(1, number(1, 1785585600)), message(9, tokens)...)
}
func providerDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		t.Fatal(e)
	}
	db, e := sql.Open("sqlite3", path)
	if e != nil {
		t.Fatal(e)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	if _, e = db.Exec("CREATE TABLE steps(idx INTEGER, metadata BLOB); CREATE TABLE gen_metadata(idx INTEGER,data BLOB); CREATE TABLE trajectory_metadata_blob(data BLOB);"); e != nil {
		t.Fatal(e)
	}
	return db
}
func billNative(s *nativeState, rows []AgyRow) (input, output, cache uint64, costUSD float64) {
	for _, row := range rows {
		u := row.Usage
		costUSDNow := pricing.EstimateCost(u.Model, u.Input, u.Output, u.CacheRead, u.CacheWrite)
		if delta := s.deltaAliased(row.DedupKey, row.Aliases, u, &costUSDNow); delta != nil {
			input += delta.usage.Input
			output += delta.usage.Output
			cache += delta.usage.CacheRead
			if delta.cost != nil {
				costUSD += *delta.cost
			}
		}
	}
	return
}
func TestSourceAGYIncrementalMatchesOneFullReadAndRecreatedDB(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conversation.db")
	db := providerDB(t, path)
	state := newNativeState()
	mark := agyMark{}
	var input, output, cache uint64
	var costUSD float64
	next := int64(1)
	lastBatch := 0
	for round := uint64(0); round < 6; round++ {
		if next > 1 {
			if _, e := db.Exec("UPDATE steps SET metadata=? WHERE idx=?", agyStep(500+round), next-1); e != nil {
				t.Fatal(e)
			}
		}
		for i := 0; i < 25; i++ {
			if _, e := db.Exec("INSERT INTO steps VALUES(?,?)", next, agyStep(10+uint64(next))); e != nil {
				t.Fatal(e)
			}
			next++
		}
		snapshot, e := readAGY(context.Background(), path, mark)
		if e != nil {
			t.Fatal(e)
		}
		lastBatch = len(snapshot.Rows)
		a, b, c, d := billNative(state, snapshot.Rows)
		input += a
		output += b
		cache += c
		costUSD += d
		mark = snapshot.Mark
	}
	if mark.Steps == nil || *mark.Steps != next-1 || lastBatch >= int(next-1) {
		t.Fatal(mark, lastBatch, next)
	}
	full, e := readAGY(context.Background(), path, agyMark{})
	if e != nil || len(full.Rows) != int(next-1) {
		t.Fatal(len(full.Rows), e)
	}
	a, b, c, d := billNative(newNativeState(), full.Rows)
	if input != a || output != b || cache != c || math.Abs(costUSD-d) >= 1e-9 {
		t.Fatal(input, output, cache, costUSD, a, b, c, d)
	}
	if _, e = db.Exec("DELETE FROM steps WHERE idx>3"); e != nil {
		t.Fatal(e)
	}
	reset, e := readAGY(context.Background(), path, mark)
	if e != nil || len(reset.Rows) != 3 || reset.Mark.Steps == nil || *reset.Mark.Steps != 3 {
		t.Fatal(reset, e)
	}
}
func TestSourceAGYHistoryReadonlyAndRevisedIdentity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "home/.gemini/antigravity-cli/conversations/conversation.db")
	db := providerDB(t, path)
	if _, e := db.Exec("INSERT INTO steps VALUES(1,?)", agyStep(20)); e != nil {
		t.Fatal(e)
	}
	if _, e := db.Exec("INSERT INTO trajectory_metadata_blob VALUES(?)", message(5, []byte("parent"))); e != nil {
		t.Fatal(e)
	}
	before, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	snapshot, e := readAGY(context.Background(), path, agyMark{})
	if e != nil || snapshot.Parent == nil || *snapshot.Parent != "parent" || len(snapshot.Rows) != 1 {
		t.Fatal(snapshot, e)
	}
	row := snapshot.Rows[0]
	if row.InputTokens != 100 || row.OutputTokens != 20 || row.CacheReadTokens != 400 || row.TimestampMS != 1785585600000 {
		t.Fatal(row)
	}
	after, e := os.ReadFile(path)
	if e != nil || string(before) != string(after) {
		t.Fatal("read changed provider DB", e)
	}
	if _, e = db.Exec("UPDATE steps SET metadata=? WHERE idx=1", agyStep(30)); e != nil {
		t.Fatal(e)
	}
	updated, e := readAGY(context.Background(), path, agyMark{})
	if e != nil || len(updated.Rows) != 1 || updated.Rows[0].Key != row.Key || updated.Rows[0].OutputTokens != 30 {
		t.Fatal(updated, e)
	}
}

func TestAGYDiscoveryExtraWinsFingerprintAndSmallFiles(t *testing.T) {
	home := t.TempDir()
	extra := filepath.Join(t.TempDir(), "extra")
	normal := filepath.Join(home, ".gemini/antigravity/conversations")
	for _, dir := range []string{extra, normal} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "shared.db"), make([]byte, 100), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(normal, "small.db"), make([]byte, 99), 0600); err != nil {
		t.Fatal(err)
	}
	files := discoverAGY(home, &extra)
	if len(files) != 1 || files[0].Path != filepath.Join(extra, "shared.db") {
		t.Fatal(files)
	}
	before := files[0].Fingerprint
	if err := os.WriteFile(files[0].Path+"-wal", []byte("wal"), 0600); err != nil {
		t.Fatal(err)
	}
	files = discoverAGY(home, &extra)
	if len(files) != 1 || files[0].Fingerprint == before {
		t.Fatal(files, before)
	}
}
func TestAGYRejectsSQLiteTypeCoercion(t *testing.T) {
	for _, statement := range []string{"INSERT INTO steps VALUES(1,'not a blob')", "INSERT INTO gen_metadata VALUES(1,NULL)", "INSERT INTO steps VALUES('not an integer',x'01')"} {
		t.Run(statement, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "conversation.db")
			db := providerDB(t, path)
			if _, err := db.Exec(statement); err != nil {
				t.Fatal(err)
			}
			if _, err := readAGY(context.Background(), path, agyMark{}); err == nil {
				t.Fatal("accepted source-incompatible SQLite type")
			}
		})
	}
}
