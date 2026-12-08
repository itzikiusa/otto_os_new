//go:build otto_clickhouse_interop

package engineintegration

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"otto/internal/connectionsrepo"
	"otto/internal/dbdrivers/clickhouse"
)

// ROOT ONLY: real onboarding/auth/workspace/connection/resource policy, native
// credentials and the original multipart/download publication service path.
func TestClickHouseDaemonNativeFileInterop(t *testing.T) {
	if os.Getenv("OTTO_CH_NATIVE_APP_TEST_PROCESS") != "1" {
		t.Skip("root-only actual daemon Native file upload/download oracle")
	}
	f := newInterop(t)
	for _, table := range []string{"native_app_source", "native_app_upload", "native_app_roundtrip", "native_app_bad"} {
		interopBulkCreate(t, f, table)
	}
	seeded := false
	if _, e := f.driver.NativeImportBlocks(context.Background(), f.config("native"), clickhouse.NativeImportRequest{Database: f.owner.Database, Table: "native_app_source"}, func(context.Context) (clickhouse.NativeBlock, error) {
		if seeded {
			return clickhouse.NativeBlock{}, io.EOF
		}
		seeded = true
		return interopBulkBlock(0, 6), nil
	}); e != nil {
		t.Fatal(e)
	}
	nativeFileAppSixRowOracle(t, f, "native_app_source", "native_app_source")
	raw := f.post(t, "SELECT * FROM "+tableName(f.owner.Database, "native_app_source")+" ORDER BY n FORMAT Native", nil, map[string]string{"max_block_size": "2", "max_threads": "1"})
	limits := clickhouse.NativeFileLimits{MaxColumns: 32, MaxRowsPerBlock: 100000, MaxElements: 1000000, MaxAllocationBytes: 16 << 20, MaxBytes: 32 << 20}
	app := newDaemonInteropApp(t, f) // actual ordinary app defaults, no codec override
	defer app.stop()
	var login struct {
		Token string `json:"token"`
		User  struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	daemonInteropJSON(t, app.request(t, "POST", "/api/v1/onboarding/root", "", map[string]any{"password": "owned native file app password", "display_name": "Owned Native File"}, 200), &login)
	if login.Token == "" || login.User.ID == "" {
		t.Fatal("real onboarding authority absent")
	}
	var workspace struct {
		ID string `json:"id"`
	}
	daemonInteropJSON(t, app.request(t, "POST", "/api/v1/workspaces", login.Token, map[string]any{"name": "Owned Native File", "root_path": filepath.Join(app.config.DataDir, "private-native-workspace")}, 200), &workspace)
	var conn connectionsrepo.Connection
	payload := map[string]any{"name": "Owned Native File Connection", "kind": "clickhouse", "params": map[string]any{"host": "127.0.0.1", "port": f.owner.NativePort, "user": "default", "database": f.owner.Database, "transport": "native", "tls": map[string]any{"mode": "disabled", "verify": true}}, "secret": nil, "first_command": nil, "environment": "dev", "read_only": false}
	daemonInteropJSON(t, app.request(t, "POST", "/api/v1/workspaces/"+workspace.ID+"/connections", login.Token, payload, 200), &conn)
	if conn.ID == "" || conn.CreatedBy != login.User.ID {
		t.Fatal("actual connection not owner-bound")
	}
	assertDaemonInteropEnforcedOwner(t, app, conn.ID, login.User.ID)
	base := "/api/v1/connections/" + conn.ID + "/db/transfers/"
	upload := func(table, token string, artifact []byte, want int) []byte {
		t.Helper()
		var encoded bytes.Buffer
		form := multipart.NewWriter(&encoded)
		meta, e := form.CreateFormField("request")
		if e != nil {
			t.Fatal(e)
		}
		e = json.NewEncoder(meta).Encode(map[string]any{"database": f.owner.Database, "table": table, "format": "Native", "input_encoding": "identity", "source": map[string]string{"kind": "upload"}, "confirm_write": true})
		if e != nil {
			t.Fatal(e)
		}
		file, e := form.CreateFormFile("file", "owned-native.bin")
		if e != nil {
			t.Fatal(e)
		}
		if _, e = file.Write(artifact); e != nil {
			t.Fatal(e)
		}
		if e = form.Close(); e != nil {
			t.Fatal(e)
		}
		req, e := http.NewRequest("POST", app.base+base+"upload", &encoded)
		if e != nil {
			t.Fatal(e)
		}
		req.Header.Set("Content-Type", form.FormDataContentType())
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		response, e := app.client.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer response.Body.Close()
		body, e := io.ReadAll(io.LimitReader(response.Body, 65537))
		if e != nil || len(body) > 65536 {
			t.Fatal("upload response bounds", e)
		}
		if response.StatusCode != want {
			t.Fatalf("actual native upload status%d want%d: %s", response.StatusCode, want, body)
		}
		return body
	}
	upload("native_app_upload", "", raw, 401)
	var result struct {
		Bytes      *uint64 `json:"bytes"`
		Rows       *uint64 `json:"rows"`
		Completion string  `json:"completion"`
		QueryID    string  `json:"query_id"`
	}
	daemonInteropJSON(t, upload("native_app_upload", login.Token, raw, 200), &result)
	if result.Bytes == nil || *result.Bytes != uint64(len(raw)) || result.Rows == nil || *result.Rows != 6 || result.Completion != "native-end-of-stream" || result.QueryID == "" {
		t.Fatal("upload completion contract", result)
	}
	nativeFileAppSixRowOracle(t, f, "native_app_upload", "native_app_source")
	// A valid first block followed by a truncated later block must not insert the
	// valid prefix. Current raw adapter errors use the shared internal serializer.
	malformed := append(append([]byte{}, raw...), raw[:len(raw)-1]...)
	upload("native_app_bad", login.Token, malformed, 500)
	count := f.post(t, "SELECT count() FROM "+tableName(f.owner.Database, "native_app_bad")+" FORMAT TabSeparated", nil)
	if string(count) != "0\n" {
		t.Fatalf("malformed later block wrote prefix: %q", count)
	}
	body, e := json.Marshal(map[string]any{"database": f.owner.Database, "statement": "SELECT * FROM " + tableName(f.owner.Database, "native_app_upload") + " ORDER BY n", "format": "Native", "output_encoding": "identity", "destination": map[string]string{"kind": "download"}})
	if e != nil {
		t.Fatal(e)
	}
	req, e := http.NewRequest("POST", app.base+base+"export?download_completion=fixed-length", bytes.NewReader(body))
	if e != nil {
		t.Fatal(e)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+login.Token)
	response, e := app.client.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	defer response.Body.Close()
	download, e := io.ReadAll(io.LimitReader(response.Body, 32<<20+1))
	if e != nil {
		t.Fatal(e)
	}
	if response.StatusCode != 200 || len(download) > 32<<20 || response.Header.Get("Content-Length") != strconv.Itoa(len(download)) || response.Header.Get("X-Otto-Artifact-Completion") != "native-end-of-stream" {
		diagnostic := download
		if len(diagnostic) > 4096 {
			diagnostic = diagnostic[:4096]
		}
		t.Fatalf("verified download metadata %d %v bytes%d body_prefix%q", response.StatusCode, response.Header, len(download), diagnostic)
	}
	dec, e := clickhouse.NewNativeFileDecoder(bytes.NewReader(download), limits)
	if e != nil {
		t.Fatal(e)
	}
	next := 0
	for {
		block, e := dec.Next(context.Background())
		if e == io.EOF {
			break
		}
		if e != nil {
			t.Fatal(e)
		}
		if e = interopBulkInspect(block, &next); e != nil {
			t.Fatal(e)
		}
	}
	if next != 6 {
		t.Fatal("download row count", next)
	}
	upload("native_app_roundtrip", login.Token, download, 200)
	nativeFileAppSixRowOracle(t, f, "native_app_roundtrip", "native_app_source")
	// Only the explicitly configured identity Native codec is advertised. The
	// actual server catalog still contains formats this local codec cannot use.
	var caps struct {
		Import        bool `json:"import"`
		Export        bool `json:"export"`
		NativeFormats bool `json:"native_formats"`
		FileFormats   []struct {
			Name            string   `json:"name"`
			InputEncodings  []string `json:"input_encodings"`
			OutputEncodings []string `json:"output_encodings"`
			Settings        bool     `json:"settings"`
		} `json:"file_formats"`
	}
	daemonInteropJSON(t, app.request(t, "GET", base+"capabilities?database="+f.owner.Database, login.Token, nil, 200), &caps)
	if !caps.Import || !caps.Export || !caps.NativeFormats || len(caps.FileFormats) != 1 || caps.FileFormats[0].Name != "Native" || strings.Join(caps.FileFormats[0].InputEncodings, ",") != "identity" || strings.Join(caps.FileFormats[0].OutputEncodings, ",") != "identity" || caps.FileFormats[0].Settings {
		t.Fatal("Native file capability over/understates the configured codec", caps)
	}
	app.stop()
}

// The original interopBulkOracle is deliberately fixed at100000 rows and stays
// unchanged. This fixture has exactly six rows; retain all its predicates with
// the independently calculated six-row goldens, plus per-ID exact values.
func nativeFileAppSixRowOracle(t *testing.T, f *interopFixture, table, original string) {
	t.Helper()
	qualified := tableName(f.owner.Database, table)
	sql := "SELECT count(),toString(sum(d32)),toString(sum(amount)),toString(sum(d128)),toString(sum(d256))," +
		"toString(min(at)),toString(max(at)),countIf(isNull(raw)),countIf(hex(ifNull(raw,''))='FF0001')," +
		"sum(length(nested)),countIf(isNull(nested[1])),countIf(nested[2]=-0.000001 AND nested[3]=0.000001)," +
		"countIf(lc='alpha'),countIf(lc='β'),countIf(length(mapKeys(ordered))=2 AND mapKeys(ordered)[1]='k' AND mapKeys(ordered)[2]='k' AND mapValues(ordered)[1]=-1 AND mapValues(ordered)[2]=9007199254740993) FROM " + qualified + " FORMAT TabSeparated"
	want := "6\t0\t0\t0\t0\t2299-01-01 00:00:00.000000\t2299-01-01 00:00:00.000005\t2\t4\t18\t6\t6\t3\t3\t6\n"
	if got := f.post(t, sql, nil); string(got) != want {
		t.Fatalf("six-row server aggregate mismatch for %s: got%q want%q", table, got, want)
	}
	relation := f.post(t, "SELECT countIf((n%2=0 AND lc='alpha') OR (n%2=1 AND lc='β')) FROM "+qualified+" FORMAT TabSeparated", nil)
	if string(relation) != "6\n" {
		t.Fatalf("six-row ID/LC relation changed for %s: %q", table, relation)
	}
	// SUM alone could hide exchanged signs or a zeroed decimal column. Bind all
	// four physical Decimal widths to each original row ID independently.
	var branches []string
	for remainder, sign := range []string{"-", "", ""} {
		var predicates []string
		for _, field := range []struct{ name, convert, unit, scale string }{
			{"d32", "toDecimal32", "0.0001", "4"}, {"amount", "toDecimal64", "0.000001", "6"},
			{"d128", "toDecimal128", "0.000000000000000001", "18"}, {"d256", "toDecimal256", "0.00000000000000000000000000000000000001", "38"},
		} {
			value := sign + field.unit
			if remainder == 1 {
				value = "0"
			}
			predicates = append(predicates, field.name+"="+field.convert+"('"+value+"',"+field.scale+")")
		}
		branches = append(branches, "(n%3="+strconv.Itoa(remainder)+" AND "+strings.Join(predicates, " AND ")+")")
	}
	signed := f.post(t, "SELECT countIf("+strings.Join(branches, " OR ")+") FROM "+qualified+" FORMAT TabSeparated", nil)
	if string(signed) != "6\n" {
		t.Fatalf("six-row decimal sign/unit relation changed for %s: %q", table, signed)
	}
	schema := f.post(t, "SELECT name,type FROM system.columns WHERE database='"+f.owner.Database+"' AND table='"+table+"' ORDER BY position FORMAT TabSeparatedRaw", nil)
	lines := strings.Split(strings.TrimSuffix(string(schema), "\n"), "\n")
	if len(lines) != len(interopBulkNames) {
		t.Fatalf("six-row server schema: %s", schema)
	}
	for i, line := range lines {
		want := interopBulkNames[i] + "\t" + interopBulkTypes[i]
		if strings.ReplaceAll(line, " ", "") != want {
			t.Fatalf("schema position%d: %q != %q", i, line, want)
		}
	}
	// Compare complete rows (not aggregates) from independent server queries.
	// Decimal text, large integer map values, binary hex/null masks, raw date
	// ticks, nested values and ordered duplicate keys all remain exact strings.
	canonical := func(name string) []byte {
		raw := f.post(t, "SELECT n,toString(d32),toString(amount),toString(d128),toString(d256),toUnixTimestamp64Micro(at),hex(ifNull(raw,'')),isNull(raw),arrayMap(x->if(isNull(x),'NULL',toString(x)),nested),lc,mapKeys(ordered),arrayMap(x->toString(x),mapValues(ordered)) FROM "+tableName(f.owner.Database, name)+" ORDER BY n FORMAT JSONCompact", nil)
		t.Logf("six-row %s raw server oracle: %s", name, raw)
		normalized, e := nativeFileOracleCanonical(raw)
		if e != nil {
			t.Fatal(e)
		}
		return normalized
	}
	expected, got := canonical(original), canonical(table)
	if !bytes.Equal(got, expected) {
		t.Fatalf("six-row exact server values/schema changed original%s target%s\n%s\n%s", original, table, expected, got)
	}
}
