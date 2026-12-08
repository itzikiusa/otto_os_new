//go:build otto_clickhouse_interop

package engineintegration

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"otto/internal/config"
	"otto/internal/connectionsrepo"
	"otto/internal/daemon"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/usage"
)

// A product workflow, not an adapter override or an expected rejection:
// owned normal onboarding -> native connection -> CSV upload -> exact grid ->
// Parquet download -> Parquet multipart upload -> exact grid + server oracle.
// Root runs only via the original owned ClickHouse interop harness; all server
// rows, daemon profile and source-loader selection remain fixture-owned.
func TestClickHouseNormalNativeParquetDecimalFileWorkflow(t *testing.T) {
	f := newInterop(t)
	ownerRaw, err := os.ReadFile(filepath.Join(required(t, "OTTO_CH_INTEROP_ROOT"), "ownership.json"))
	if err != nil {
		t.Fatal(err)
	}
	var artifact struct {
		Path string `json:"server_binary"`
		SHA  string `json:"server_sha256"`
	}
	if err = json.Unmarshal(ownerRaw, &artifact); err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(artifact.Path) || (artifact.SHA != "9e7ab3892e042a75a7cf21acedb943a69c34bd8eebd1faf314b764fcc68f7019" && artifact.SHA != "96399ddf8dd9edcfaf2807b901fcda4453059ccc8852546b4e2c49144688a63d") {
		t.Fatal("owned fixture must select an existing verified shipped artifact")
	}
	analytics := &nativeCLIAppNoAnalytics{}
	app := newDaemonInteropApp(t, f, func(options *daemon.BootOptions) {
		if options.NativeCLITransfers != nil {
			t.Fatal("native adapter override bypasses normal selection")
		}
		home, ok := options.Home()
		if !ok {
			t.Fatal("private HOME missing")
		}
		cfg := config.Config{DataDir: filepath.Join(filepath.Dir(home), "profile")}
		if err := os.MkdirAll(cfg.DataDir, 0700); err != nil {
			t.Fatal(err)
		}
		db, err := state.Open(context.Background(), cfg.DBPath())
		if err != nil {
			t.Fatal(err)
		}
		selected := usage.DefaultConfig()
		selected.Enabled = false
		selected.ClickHousePath = &artifact.Path
		raw, err := json.Marshal(selected)
		if err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
		putErr := settings.New(db).Put(context.Background(), "usage", raw)
		closeErr := db.Close()
		if putErr != nil || closeErr != nil {
			t.Fatal(putErr, closeErr)
		}
		options.Usage.Engine.Locate = nil
		options.Usage.Engine.ClickHouse.Starter = analytics
	})
	defer app.stop()
	var login struct {
		Token string `json:"token"`
		User  struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	daemonInteropJSON(t, app.request(t, "POST", "/api/v1/onboarding/root", "", map[string]any{"password": "owned parquet workflow password", "display_name": "Owned Parquet Workflow"}, 200), &login)
	if login.Token == "" || login.User.ID == "" {
		t.Fatal("actual onboarding session absent")
	}
	var workspace struct {
		ID string `json:"id"`
	}
	daemonInteropJSON(t, app.request(t, "POST", "/api/v1/workspaces", login.Token, map[string]any{"name": "Owned Parquet", "root_path": filepath.Join(app.config.DataDir, "owned-parquet-workspace")}, 200), &workspace)
	var conn connectionsrepo.Connection
	daemonInteropJSON(t, app.request(t, "POST", "/api/v1/workspaces/"+workspace.ID+"/connections", login.Token, map[string]any{"name": "Owned Parquet Native", "kind": "clickhouse", "params": map[string]any{"host": "127.0.0.1", "port": f.owner.NativePort, "user": "default", "database": f.owner.Database, "transport": "native", "tls": map[string]any{"mode": "disabled", "verify": true}}, "secret": nil, "first_command": nil, "environment": "dev", "read_only": false}, 200), &conn)
	if conn.ID == "" || conn.CreatedBy != login.User.ID {
		t.Fatal("normal selected connection is not owner-bound")
	}
	assertDaemonInteropEnforcedOwner(t, app, conn.ID, login.User.ID)
	base := "/api/v1/connections/" + conn.ID + "/db/transfers/"
	var formats []struct {
		Name   string `json:"name"`
		Input  bool   `json:"input"`
		Output bool   `json:"output"`
	}
	daemonInteropJSON(t, app.request(t, "GET", base+"formats?database="+f.owner.Database, login.Token, nil, 200), &formats)
	serverParquet := false
	for _, format := range formats {
		if format.Name == "Parquet" {
			serverParquet = format.Input && format.Output
		}
	}
	if !serverParquet {
		t.Fatal("owned server catalog lacks required Parquet directions; fixture is not a qualification target")
	}
	var caps struct {
		Transport   string `json:"transport"`
		Import      bool   `json:"import"`
		Export      bool   `json:"export"`
		FileFormats []struct {
			Name   string `json:"name"`
			Input  bool   `json:"input"`
			Output bool   `json:"output"`
		} `json:"file_formats"`
	}
	daemonInteropJSON(t, app.request(t, "GET", base+"capabilities?database="+f.owner.Database, login.Token, nil, 200), &caps)
	nativeParquet := false
	for _, format := range caps.FileFormats {
		if format.Name == "Parquet" {
			nativeParquet = format.Input && format.Output
		}
	}
	if caps.Transport != "native" || !caps.Import || !caps.Export || !nativeParquet {
		t.Fatalf("normal native connection must offer full Parquet workflow when server+selected client support it: %+v", caps)
	}
	amounts := []string{"0.000000", "0.000001", "-0.000001", "999999999999.999999", "-999999999999.999999", "1.230000"}
	source, target := "parquet_workflow_source", "parquet_workflow_roundtrip"
	for _, table := range []string{source, target} {
		f.post(t, "CREATE TABLE "+tableName(f.owner.Database, table)+" (n UInt32,amount Decimal(18,6),nullable Nullable(Decimal(18,6)),note String) ENGINE=Memory", nil)
	}
	upload := func(table, format string, data []byte) {
		t.Helper()
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		meta, err := form.CreateFormField("request")
		if err != nil {
			t.Fatal(err)
		}
		if err = json.NewEncoder(meta).Encode(map[string]any{"database": f.owner.Database, "table": table, "format": format, "input_encoding": "identity", "source": map[string]string{"kind": "upload"}, "confirm_write": true}); err != nil {
			t.Fatal(err)
		}
		file, err := form.CreateFormFile("file", "owned-data.bin")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = file.Write(data); err != nil {
			t.Fatal(err)
		}
		if err = form.Close(); err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest("POST", app.base+base+"upload", &body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+login.Token)
		req.Header.Set("Content-Type", form.FormDataContentType())
		res, err := app.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, readErr := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		closeErr := res.Body.Close()
		if readErr != nil || closeErr != nil || res.StatusCode != 200 {
			t.Fatalf("actual %s upload status%d %s %v %v", format, res.StatusCode, raw, readErr, closeErr)
		}
		var result struct {
			Completion string  `json:"completion"`
			Bytes      *uint64 `json:"bytes"`
		}
		daemonInteropJSON(t, raw, &result)
		if result.Completion != "native-end-of-stream" || result.Bytes == nil || *result.Bytes != uint64(len(data)) {
			t.Fatal("native upload did not verify complete artifact EOF", result)
		}
	}
	assertGrid := func(table string) {
		t.Helper()
		var got daemonInteropResult
		daemonInteropJSON(t, app.request(t, "POST", "/api/v1/connections/"+conn.ID+"/db/query", login.Token, map[string]any{"statement": "SELECT n,amount,nullable,note FROM " + tableName(f.owner.Database, table) + " ORDER BY n", "node": "db:" + f.owner.Database, "max_rows": 100, "timeout_ms": 15000}, 200), &got)
		if got.Errored || got.Truncated || got.CellsTruncated || got.Stats.RowCount != 6 || len(got.Rows) != 6 || len(got.Columns) != 4 {
			t.Fatal("actual grid lost complete imported rows", got)
		}
		if got.Columns[1].TypeHint == nil || strings.ReplaceAll(*got.Columns[1].TypeHint, " ", "") != "Decimal(18,6)" {
			t.Fatal("normal grid decimal metadata changed", got.Columns)
		}
		for i, row := range got.Rows {
			var nullable any
			if i%2 != 0 {
				nullable = amounts[i]
			}
			want := []any{json.Number(strconv.Itoa(i + 1)), amounts[i], nullable, "line,β\n" + strconv.Itoa(i)}
			if !reflect.DeepEqual(row, want) {
				t.Fatalf("grid row%d got%#v want%#v", i, row, want)
			}
		}
		assertS3InteropRows(t, f, table, amounts)
	}
	var csvData bytes.Buffer
	writer := csv.NewWriter(&csvData)
	if err = writer.Write([]string{"n", "amount", "nullable", "note"}); err != nil {
		t.Fatal(err)
	}
	for i, amount := range amounts {
		nullable := amount
		if i%2 == 0 {
			nullable = `\N`
		}
		if err = writer.Write([]string{strconv.Itoa(i + 1), amount, nullable, "line,β\n" + strconv.Itoa(i)}); err != nil {
			t.Fatal(err)
		}
	}
	writer.Flush()
	if err = writer.Error(); err != nil {
		t.Fatal(err)
	}
	upload(source, "CSVWithNames", csvData.Bytes())
	assertGrid(source)
	payload, err := json.Marshal(map[string]any{"database": f.owner.Database, "statement": "SELECT n,amount,nullable,note FROM " + tableName(f.owner.Database, source) + " ORDER BY n", "format": "Parquet", "output_encoding": "identity", "destination": map[string]string{"kind": "download"}})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest("POST", app.base+base+"export?download_completion=fixed-length", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+login.Token)
	req.Header.Set("Content-Type", "application/json")
	res, err := app.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	parquet, readErr := io.ReadAll(io.LimitReader(res.Body, 8<<20+1))
	closeErr := res.Body.Close()
	if readErr != nil || closeErr != nil || res.StatusCode != 200 || len(parquet) > 8<<20 || res.Header.Get("Content-Length") != strconv.Itoa(len(parquet)) || res.Header.Get("X-Otto-Artifact-Completion") != "native-end-of-stream" {
		t.Fatalf("verified Parquet download status%d headers%v bytes%d errors%v/%v", res.StatusCode, res.Header, len(parquet), readErr, closeErr)
	}
	if len(parquet) < 8 || string(parquet[:4]) != "PAR1" || string(parquet[len(parquet)-4:]) != "PAR1" {
		t.Fatal("download was not a complete actual Parquet artifact")
	}
	upload(target, "Parquet", parquet)
	assertGrid(target)
	if analytics.starts.Load() != 0 {
		t.Fatal("file transfer started disabled analytics sidecar")
	}
	t.Logf("normal native Parquet workflow qualified selected_sha=%s exactDecimal18,6/null/UTF8 sixrows, actual multipart/verifieddownload and original owned cleanup", artifact.SHA)
}
