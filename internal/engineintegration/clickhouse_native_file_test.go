//go:build otto_clickhouse_interop

package engineintegration

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"otto/internal/dbdrivers/clickhouse"
)

// ROOT ONLY. The existing harness starts only the explicitly selected owned
// artifact and records its pre-launch hash; this test never starts a server.
func TestClickHouseNativeFileCodecOracle(t *testing.T) {
	if os.Getenv("OTTO_CH_NATIVE_FILE_TEST_PROCESS") != "1" {
		t.Skip("root-only owned ClickHouse Native file oracle; enable with interop --include-native-files")
	}
	f := newInterop(t)
	ownership, e := os.ReadFile(filepath.Join(required(t, "OTTO_CH_INTEROP_ROOT"), "ownership.json"))
	if e != nil {
		t.Fatal(e)
	}
	var artifact struct {
		Path string `json:"server_binary"`
		SHA  string `json:"server_sha256"`
	}
	if e = json.Unmarshal(ownership, &artifact); e != nil {
		t.Fatal(e)
	}
	if !filepath.IsAbs(artifact.Path) || len(artifact.SHA) != 64 {
		t.Fatal("owned selected server artifact hash missing")
	}
	source, e := os.Open(artifact.Path)
	if e != nil {
		t.Fatal(e)
	}
	h := sha256.New()
	_, e = io.Copy(h, source)
	source.Close()
	if e != nil || hex.EncodeToString(h.Sum(nil)) != artifact.SHA {
		t.Fatal("selected server artifact changed since pre-launch hash", e)
	}
	t.Logf("owned server artifact %s sha256=%s", artifact.Path, artifact.SHA)
	limits := clickhouse.NativeFileLimits{MaxColumns: 32, MaxRowsPerBlock: 100000, MaxElements: 1000000, MaxAllocationBytes: 16 << 20, MaxBytes: 32 << 20}
	ctx := context.Background()
	for _, table := range []string{"native_file_source", "native_file_from_server", "native_file_from_client"} {
		interopBulkCreate(t, f, table)
	}
	seeded := false
	_, e = f.driver.NativeImportBlocks(ctx, f.config("native"), clickhouse.NativeImportRequest{Database: f.owner.Database, Table: "native_file_source"}, func(context.Context) (clickhouse.NativeBlock, error) {
		if seeded {
			return clickhouse.NativeBlock{}, io.EOF
		}
		seeded = true
		return interopBulkBlock(0, 6), nil
	})
	if e != nil {
		t.Fatal(e)
	}
	canonical := func(table string) []byte {
		raw := f.post(t, "SELECT n,toString(d32),toString(amount),toString(d128),toString(d256),toUnixTimestamp64Micro(at),hex(ifNull(raw,'')),isNull(raw),arrayMap(x->if(isNull(x),'NULL',toString(x)),nested),lc,mapKeys(ordered),arrayMap(x->toString(x),mapValues(ordered)) FROM "+tableName(f.owner.Database, table)+" ORDER BY n FORMAT JSONCompact", nil)
		t.Logf("server oracle %s raw JSONCompact: %s", table, raw)
		view, err := nativeFileOracleCanonical(raw)
		if err != nil {
			t.Fatal("invalid independent server oracle", err)
		}
		return view
	}
	expected := canonical("native_file_source")
	// An independent server predicate binds every Decimal(18,6) unit/sign to IDs.
	counts := f.post(t, "SELECT count(),countIf((n%3=0 AND amount=toDecimal64('-0.000001',6)) OR (n%3=1 AND amount=toDecimal64('0',6)) OR (n%3=2 AND amount=toDecimal64('0.000001',6))) FROM "+tableName(f.owner.Database, "native_file_source")+" FORMAT TabSeparated", nil)
	if string(counts) != "6\t6\n" {
		t.Fatalf("server decimal source precondition: %q", counts)
	}
	raw := f.post(t, "SELECT * FROM "+tableName(f.owner.Database, "native_file_source")+" ORDER BY n FORMAT Native", nil, map[string]string{"max_block_size": "2", "max_threads": "1"})
	if len(raw) == 0 {
		t.Fatal("nonempty server Native export returned no bytes")
	}
	sum := sha256.Sum256(raw)
	t.Logf("server Native artifact bytes=%d sha256=%x", len(raw), sum)
	dec, e := clickhouse.NewNativeFileDecoder(bytes.NewReader(raw), limits)
	if e != nil {
		t.Fatal(e)
	}
	next := 0
	// Preflight the ENTIRE untrusted artifact before any target INSERT is started.
	for {
		b, err := dec.Next(ctx)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal("server Native file dialect", err)
		}
		if err = interopBulkInspect(b, &next); err != nil {
			t.Fatal(err)
		}
	}
	if next != 6 {
		t.Fatal("server Native file row count", next)
	}
	dec, e = clickhouse.NewNativeFileDecoder(bytes.NewReader(raw), limits)
	if e != nil {
		t.Fatal(e)
	}
	_, e = f.driver.NativeImportBlocks(ctx, f.config("native"), clickhouse.NativeImportRequest{Database: f.owner.Database, Table: "native_file_from_server"}, dec.Next)
	if e != nil {
		t.Fatal("server file physical native reimport", e)
	}
	if got := canonical("native_file_from_server"); !bytes.Equal(got, expected) {
		t.Fatalf("server-file reimport changed values\n%s\n%s", got, expected)
	}
	var encoded bytes.Buffer
	enc, e := clickhouse.NewNativeFileEncoder(&encoded, limits)
	if e != nil {
		t.Fatal(e)
	}
	next = 0
	_, e = f.driver.NativeExportBlocks(ctx, f.config("native"), clickhouse.NativeExportRequest{Database: f.owner.Database, Statement: "SELECT * FROM " + tableName(f.owner.Database, "native_file_source") + " ORDER BY n"}, func(run context.Context, b clickhouse.NativeBlock) error {
		if b.Rows == 0 {
			return nil
		}
		if e := interopBulkInspect(b, &next); e != nil {
			return e
		}
		return enc.Write(run, b)
	})
	if e != nil || next != 6 {
		t.Fatal("client Native file from typed native export", next, e)
	}
	f.post(t, "INSERT INTO "+tableName(f.owner.Database, "native_file_from_client")+" FORMAT Native", encoded.Bytes())
	if got := canonical("native_file_from_client"); !bytes.Equal(got, expected) {
		t.Fatalf("client Native file accepted but values changed\n%s\n%s", got, expected)
	}
	zero := f.post(t, "SELECT * FROM "+tableName(f.owner.Database, "native_file_source")+" WHERE 0 FORMAT Native", nil)
	zd, e := clickhouse.NewNativeFileDecoder(bytes.NewReader(zero), limits)
	if e != nil {
		t.Fatal(e)
	}
	zeroRows := 0
	for {
		b, err := zd.Next(ctx)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal("empty server Native dialect", err)
		}
		zeroRows += b.Rows
	}
	if zeroRows != 0 {
		t.Fatal("zero-row file invented rows")
	}
	truncated := 0
	for cut := 1; cut < len(raw); cut++ {
		if cut > 64 && cut < len(raw)-64 {
			continue
		}
		d, e := clickhouse.NewNativeFileDecoder(bytes.NewReader(raw[:cut]), limits)
		if e != nil {
			t.Fatal(e)
		}
		bad := false
		for {
			_, e = d.Next(ctx)
			if e == io.EOF {
				break
			}
			if e != nil {
				bad = true
				break
			}
		}
		if bad {
			truncated++
		}
		if !bad {
			// A cut at a real block boundary is a complete Native stream, not truncation.
			// It is valid to accept it; rowcount differs and caller's exact-length grant
			// must independently reject an incomplete transfer. No terminal marker exists.
			t.Logf("Native prefix at byte%d ended at a complete block boundary", cut)
		}
	}
	if truncated == 0 {
		t.Fatal("no partial Native header or column was rejected")
	}
	if len(expected) == 0 {
		t.Fatal("independent server oracle empty")
	}
}

func TestNativeFileOracleComparisonIgnoresOnlyExecutionStatistics(t *testing.T) {
	base := []byte(`{"meta":[{"name":"amount","type":"String"}],"data":[["0.000001",9007199254740993]],"rows":1,"statistics":{"elapsed":0.001134,"rows_read":1,"bytes_read":19}}`)
	other := bytes.ReplaceAll(base, []byte("0.001134"), []byte("0.002432"))
	a, err := nativeFileOracleCanonical(base)
	if err != nil {
		t.Fatal(err)
	}
	b, err := nativeFileOracleCanonical(other)
	if err != nil || !bytes.Equal(a, b) {
		t.Fatal("elapsed-only difference changed oracle", string(a), string(b), err)
	}
	for _, pair := range [][2]string{{"0.000001", "0.000002"}, {"9007199254740993", "9007199254740992"}, {`"String"`, `"UInt64"`}, {`"rows":1`, `"rows":2`}, {`"rows_read":1`, `"rows_read":2`}, {`"bytes_read":19`, `"bytes_read":20`}} {
		changed, err := nativeFileOracleCanonical(bytes.ReplaceAll(base, []byte(pair[0]), []byte(pair[1])))
		if err != nil || bytes.Equal(a, changed) {
			t.Fatal("oracle lost value/schema/row predicate", pair, err)
		}
	}
	if _, err := nativeFileOracleCanonical([]byte(`{"statistics":{}}`)); err == nil {
		t.Fatal("missing oracle fields accepted")
	}
}

// Only elapsed is nondeterministic in this oracle; retain other statistics.
// RawMessage preserves exact numeric lexemes, including integers above 2^53.
func nativeFileOracleCanonical(raw []byte) ([]byte, error) {
	var view struct {
		Meta json.RawMessage `json:"meta"`
		Data json.RawMessage `json:"data"`
		Rows *uint64         `json:"rows"`
	}
	if err := json.Unmarshal(raw, &view); err != nil {
		return nil, err
	}
	if view.Rows == nil || len(bytes.TrimSpace(view.Meta)) == 0 || bytes.TrimSpace(view.Meta)[0] != '[' || len(bytes.TrimSpace(view.Data)) == 0 || bytes.TrimSpace(view.Data)[0] != '[' {
		return nil, errors.New("JSONCompact oracle requires meta, data and rows")
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, err
	}
	if rawStats, ok := envelope["statistics"]; ok {
		var stats map[string]json.RawMessage
		if err := json.Unmarshal(rawStats, &stats); err != nil {
			return nil, err
		}
		delete(stats, "elapsed")
		encoded, err := json.Marshal(stats)
		if err != nil {
			return nil, err
		}
		envelope["statistics"] = encoded
	}
	return json.Marshal(envelope)
}
