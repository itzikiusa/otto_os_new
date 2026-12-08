//go:build otto_clickhouse_interop

package engineintegration

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/klauspost/compress/zstd"
	"otto/internal/config"
	"otto/internal/connectionsrepo"
	"otto/internal/daemon"
	"otto/internal/dbdrivers/clickhouse"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/usage"
)

// Count only forbidden analytics-side server starts. The actual native format
// client continues through normal shared database composition and ownedcommand.
type nativeCLIAppNoAnalytics struct{ starts atomic.Int32 }

func (s *nativeCLIAppNoAnalytics) Start(context.Context, string, string) (usage.Process, string, error) {
	s.starts.Add(1)
	return nil, "", errors.New("disabled analytics must not start a sidecar")
}

func TestClickHouseDaemonNativeCLIFormatsInterop(t *testing.T) {
	f := newInterop(t)
	const selected = "/Users/otto-dev/Library/Application Support/Otto/bin/clickhouse"
	const selectedSHA = "9e7ab3892e042a75a7cf21acedb943a69c34bd8eebd1faf314b764fcc68f7019"
	root := required(t, "OTTO_CH_INTEROP_ROOT")
	ownerRaw, err := os.ReadFile(filepath.Join(root, "ownership.json"))
	if err != nil {
		t.Fatal(err)
	}
	var owner struct {
		Binary string `json:"server_binary"`
		SHA    string `json:"server_sha256"`
	}
	if err = json.Unmarshal(ownerRaw, &owner); err != nil || owner.Binary != selected || owner.SHA != selectedSHA {
		t.Fatal("actual selected native artifact mismatch", err)
	}
	analytics := &nativeCLIAppNoAnalytics{}
	var sourceHome string
	app := newDaemonInteropApp(t, f, func(options *daemon.BootOptions) {
		if options.NativeCLITransfers != nil {
			t.Fatal("native CLI override would bypass normal host activation")
		}
		home, ok := options.Home()
		if !ok {
			t.Fatal("private captured HOME absent")
		}
		sourceHome = home
		// Seed only this fixture's not-yet-open daemon database, then close its writer
		// before Server.Run acquires the normal profile and opens the actual Store.
		cfg := config.Config{DataDir: filepath.Join(filepath.Dir(home), "profile")}
		if err := os.MkdirAll(cfg.DataDir, 0700); err != nil {
			t.Fatal(err)
		}
		store, err := state.Open(context.Background(), cfg.DBPath())
		if err != nil {
			t.Fatal(err)
		}
		usageConfig := usage.DefaultConfig()
		usageConfig.Enabled = false
		path := selected
		usageConfig.ClickHousePath = &path
		raw, err := json.Marshal(usageConfig)
		if err != nil {
			_ = store.Close()
			t.Fatal(err)
		}
		putErr := settings.New(store).Put(context.Background(), "usage", raw)
		closeErr := store.Close()
		if putErr != nil || closeErr != nil {
			t.Fatal(putErr, closeErr)
		}
		// nil uses the ORIGINAL source loader, whose configured path resolves before
		// fallback discovery. This does not inject a selected artifact or a Driver.
		options.Usage.Engine.Locate = nil
		options.Usage.Engine.ClickHouse.Starter = analytics
		if options.NativeCLITransfers != nil {
			t.Fatal("native CLI transfer override set")
		}
	})
	defer app.stop()
	var login struct {
		Token string `json:"token"`
		User  struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	daemonInteropJSON(t, app.request(t, "POST", "/api/v1/onboarding/root", "", map[string]any{"password": "owned native CLI app password", "display_name": "Owned Native CLI"}, 200), &login)
	if login.Token == "" || login.User.ID == "" {
		t.Fatal("real onboarding session authority absent")
	}

	app.request(t, "GET", "/api/v1/auth/me", "", nil, 401)
	var me struct {
		User struct {
			ID string `json:"id"`
		} `json:"user"`
		RealUser struct {
			ID string `json:"id"`
		} `json:"real_user"`
		Impersonating bool `json:"impersonating"`
	}
	daemonInteropJSON(t, app.request(t, "GET", "/api/v1/auth/me", login.Token, nil, 200), &me)
	if me.User.ID != login.User.ID || me.RealUser.ID != login.User.ID || me.Impersonating {
		t.Fatal("actual authenticated session identity changed", me)
	}
	var workspace struct {
		ID string `json:"id"`
	}
	daemonInteropJSON(t, app.request(t, "POST", "/api/v1/workspaces", login.Token, map[string]any{"name": "Owned Native CLI", "root_path": filepath.Join(app.config.DataDir, "private-native-cli-workspace")}, 200), &workspace)
	var conn connectionsrepo.Connection
	payload := map[string]any{"name": "Owned Native CLI Connection", "kind": "clickhouse", "params": map[string]any{"host": "127.0.0.1", "port": f.owner.NativePort, "user": "default", "database": f.owner.Database, "transport": "native", "tls": map[string]any{"mode": "disabled", "verify": true}}, "secret": nil, "first_command": nil, "environment": "dev", "read_only": false}
	daemonInteropJSON(t, app.request(t, "POST", "/api/v1/workspaces/"+workspace.ID+"/connections", login.Token, payload, 200), &conn)
	if conn.ID == "" || conn.CreatedBy != login.User.ID || conn.Kind != connectionsrepo.Clickhouse {
		t.Fatal("actual connection owner/kind missing", conn)
	}
	assertDaemonInteropEnforcedOwner(t, app, conn.ID, login.User.ID)
	base := "/api/v1/connections/" + conn.ID + "/db/transfers/"
	status := func(wantBinary string) {
		t.Helper()
		var got struct {
			Available bool    `json:"available"`
			Enabled   bool    `json:"enabled"`
			Binary    *string `json:"binary"`
		}
		daemonInteropJSON(t, app.request(t, "GET", "/api/v1/usage/status", login.Token, nil, 200), &got)
		if got.Enabled || got.Available || got.Binary == nil || *got.Binary != wantBinary || analytics.starts.Load() != 0 {
			t.Fatal("normal loader selection depends on analytics startup", got, analytics.starts.Load())
		}
	}
	status(selected)
	assertCaps := func() {
		t.Helper()
		app.request(t, "GET", base+"capabilities?database="+f.owner.Database, "", nil, 401)
		var caps struct {
			Transport     string `json:"transport"`
			NativeFormats bool   `json:"native_formats"`
			Import        bool   `json:"import"`
			Export        bool   `json:"export"`
			FileFormats   []struct {
				Name            string   `json:"name"`
				Input           bool     `json:"input"`
				Output          bool     `json:"output"`
				InputEncodings  []string `json:"input_encodings"`
				OutputEncodings []string `json:"output_encodings"`
				Settings        bool     `json:"settings"`
			} `json:"file_formats"`
		}
		daemonInteropJSON(t, app.request(t, "GET", base+"capabilities?database="+f.owner.Database, login.Token, nil, 200), &caps)
		// The original rewrite-only count of three was a qualification policy,
		// not an original-app assertion. Generic support now requires the exact
		// selected artifact/current server intersection, including one-way formats.
		var remote []clickhouse.FormatInfo
		daemonInteropJSON(t, app.request(t, "GET", base+"formats?database="+f.owner.Database, login.Token, nil, 200), &remote)
		local := map[string]clickhouse.FormatInfo{}
		for _, f := range clickhouse.NativeCLILocalFormats() {
			local[f.Name] = f
		}
		expected := map[string]clickhouse.FormatInfo{}
		for _, f := range remote {
			l, ok := local[f.Name]
			if !ok {
				continue
			}
			f.Input, f.Output = f.Input && l.Input, f.Output && l.Output
			if f.Input || f.Output {
				expected[f.Name] = f
			}
		}
		if !caps.Import || !caps.Export || !caps.NativeFormats || caps.Transport != "native" || len(caps.FileFormats) != len(expected) {
			t.Fatal("normal selected driver exact capability inventory absent", caps)
		}
		seen := map[string]bool{}
		for _, format := range caps.FileFormats {
			if seen[format.Name] {
				t.Fatal("duplicate format capability", format.Name)
			}
			seen[format.Name] = true
			want, ok := expected[format.Name]
			if !ok || format.Input != want.Input || format.Output != want.Output {
				t.Fatal("native capability differs from actual local/server direction intersection", format, want)
			}
			switch format.Name {
			case "Native":
				if strings.Join(format.InputEncodings, ",") != "identity" || strings.Join(format.OutputEncodings, ",") != "identity" || format.Settings {
					t.Fatal("original Native codec identity/settings contract changed", format)
				}
			case "CSVWithNames", "JSONEachRow":
				if strings.Join(format.InputEncodings, ",") != "identity,gzip,zstd" || strings.Join(format.OutputEncodings, ",") != "identity,gzip,zstd" || !format.Settings {
					t.Fatal("qualified CSV/JSON exact encoding/settings contract changed", format)
				}
			default:
				encodings := func(enabled bool) string {
					if enabled {
						return "identity,gzip,zstd"
					}
					return ""
				}
				if strings.Join(format.InputEncodings, ",") != encodings(want.Input) || strings.Join(format.OutputEncodings, ",") != encodings(want.Output) || !format.Settings {
					t.Fatal("generic native exact direction/encoding/settings contract changed", format)
				}
			}
		}
		for _, name := range []string{"Native", "CSVWithNames", "JSONEachRow"} {
			if !expected[name].Input || !expected[name].Output {
				t.Fatal("original three format directions missing", name)
			}
			if !seen[name] {
				t.Fatal("expected qualified format missing", name)
			}
		}
	}

	assertCaps()
	for _, method := range []string{"OPTIONS", "HEAD"} {
		request, err := http.NewRequest(method, app.base+base+"capabilities?database="+f.owner.Database, nil)
		if err != nil {
			t.Fatal(err)
		}
		if method == "HEAD" {
			request.Header.Set("Authorization", "Bearer "+login.Token)
		}
		response, err := app.client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		body, readErr := io.ReadAll(io.LimitReader(response.Body, 1025))
		closeErr := response.Body.Close()
		if readErr != nil || closeErr != nil || response.StatusCode != 200 || len(body) != 0 {
			t.Fatal("mounted source OPTIONS/HEAD contract", method, response.StatusCode, len(body), readErr, closeErr)
		}
		if method == "OPTIONS" && response.Header.Get("Access-Control-Allow-Methods") != "GET,POST,PUT,PATCH,DELETE,OPTIONS" {
			t.Fatal("normal outer CORS options contract changed", response.Header)
		}
	}
	amounts := []string{"0.000000", "0.000001", "-0.000001", "999999999999.999999", "-999999999999.999999", "1.230000"}
	type result struct {
		Bytes      *uint64 `json:"bytes"`
		QueryID    string  `json:"query_id"`
		Completion string  `json:"completion"`
	}
	upload := func(t *testing.T, table, format, encoding, token string, artifact []byte, want int) result {
		t.Helper()
		var buf bytes.Buffer
		form := multipart.NewWriter(&buf)
		meta, err := form.CreateFormField("request")
		if err != nil {
			t.Fatal(err)
		}
		if err = json.NewEncoder(meta).Encode(map[string]any{"database": f.owner.Database, "table": table, "format": format, "input_encoding": encoding, "source": map[string]string{"kind": "upload"}, "confirm_write": true}); err != nil {
			t.Fatal(err)
		}
		file, err := form.CreateFormFile("file", "owned-native-cli-artifact.bin")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = file.Write(artifact); err != nil {
			t.Fatal(err)
		}
		if err = form.Close(); err != nil {
			t.Fatal(err)
		}
		request, err := http.NewRequest("POST", app.base+base+"upload", &buf)
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Content-Type", form.FormDataContentType())
		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		response, err := app.client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(response.Body, 65537))
		if err != nil || len(raw) > 65536 || response.StatusCode != want {
			t.Fatalf("actual native app upload status%d want%d body%q err%v", response.StatusCode, want, raw, err)
		}
		var got result
		if want == 200 {
			daemonInteropJSON(t, raw, &got)
			if got.Completion != "native-end-of-stream" || got.QueryID == "" || got.Bytes == nil || *got.Bytes != uint64(len(artifact)) {
				t.Fatal("actual upload completion/encoded byte count", got, len(artifact))
			}
		}
		return got
	}
	download := func(t *testing.T, table, format, encoding string) []byte {
		t.Helper()
		body, err := json.Marshal(map[string]any{"database": f.owner.Database, "statement": "SELECT n,amount,nullable,note FROM " + tableName(f.owner.Database, table) + " ORDER BY n", "format": format, "output_encoding": encoding, "settings": map[string]string{"output_format_json_quote_decimals": "1"}, "destination": map[string]string{"kind": "download"}})
		if err != nil {
			t.Fatal(err)
		}
		request, err := http.NewRequest("POST", app.base+base+"export?download_completion=fixed-length", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer "+login.Token)
		response, err := app.client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		data, err := io.ReadAll(io.LimitReader(response.Body, 8<<20+1))
		if err != nil || len(data) > 8<<20 || response.StatusCode != 200 || response.Header.Get("Content-Length") != strconv.Itoa(len(data)) || response.Header.Get("X-Otto-Artifact-Completion") != "native-end-of-stream" {
			t.Fatalf("actual fixed native download status%d headers%v bytes%d err%v body%q", response.StatusCode, response.Header, len(data), err, data)
		}
		return data
	}
	queryRows := func(t *testing.T, table string) {
		t.Helper()
		query := map[string]any{"statement": "SELECT n,amount,nullable,note FROM " + tableName(f.owner.Database, table) + " ORDER BY n", "node": "db:" + f.owner.Database, "max_rows": 100, "timeout_ms": 15000}
		app.request(t, "POST", "/api/v1/connections/"+conn.ID+"/db/query", "", query, 401)
		var rows daemonInteropResult
		daemonInteropJSON(t, app.request(t, "POST", "/api/v1/connections/"+conn.ID+"/db/query", login.Token, query, 200), &rows)
		if rows.Errored || rows.Truncated || rows.CellsTruncated || rows.Stats.RowCount != 6 || len(rows.Rows) != 6 || len(rows.Columns) != 4 {
			t.Fatal("actual mounted native grid lost complete rows", rows)
		}
		if rows.Columns[1].TypeHint == nil || strings.ReplaceAll(*rows.Columns[1].TypeHint, " ", "") != "Decimal(18,6)" {
			t.Fatal("native Decimal18,6 metadata lost", rows.Columns)
		}
		for i, row := range rows.Rows {
			var nullable any
			if i%2 != 0 {
				nullable = amounts[i]
			}
			want := []any{json.Number(strconv.Itoa(i + 1)), amounts[i], nullable, "line,β\n" + strconv.Itoa(i)}
			if !reflect.DeepEqual(row, want) {
				t.Fatalf("actual mounted native row%d got%#v want%#v", i, row, want)
			}
		}
	}
	for _, format := range []string{"CSVWithNames", "JSONEachRow"} {
		for _, encoding := range []string{"identity", "gzip", "zstd"} {
			t.Run(format+"/"+encoding, func(t *testing.T) {
				stem := "native_cli_app_" + strings.ToLower(format) + "_" + encoding
				for _, suffix := range []string{"_source", "_roundtrip"} {
					f.post(t, "CREATE TABLE "+tableName(f.owner.Database, stem+suffix)+" (n UInt32,amount Decimal(18,6),nullable Nullable(Decimal(18,6)),note String) ENGINE=Memory", nil)
				}
				var plain bytes.Buffer
				if format == "CSVWithNames" {
					writer := csv.NewWriter(&plain)
					if err := writer.Write([]string{"n", "amount", "nullable", "note"}); err != nil {
						t.Fatal(err)
					}
					for i, amount := range amounts {
						nullable := amount
						if i%2 == 0 {
							nullable = `\N`
						}
						if err := writer.Write([]string{strconv.Itoa(i + 1), amount, nullable, "line,β\n" + strconv.Itoa(i)}); err != nil {
							t.Fatal(err)
						}
					}
					writer.Flush()
					if err := writer.Error(); err != nil {
						t.Fatal(err)
					}
				} else {
					encoder := json.NewEncoder(&plain)
					for i, amount := range amounts {
						var nullable any
						if i%2 != 0 {
							nullable = amount
						}
						if err := encoder.Encode(map[string]any{"n": i + 1, "amount": amount, "nullable": nullable, "note": "line,β\n" + strconv.Itoa(i)}); err != nil {
							t.Fatal(err)
						}
					}
				}
				artifact := nativeCLIAppEncode(t, plain.Bytes(), encoding)
				upload(t, stem+"_source", format, encoding, "", artifact, 401)
				upload(t, stem+"_source", format, encoding, login.Token, artifact, 200)
				queryRows(t, stem+"_source")
				exported := download(t, stem+"_source", format, encoding)
				nativeCLIAppArtifactRows(t, nativeCLIAppDecode(t, exported, encoding), format, amounts)
				upload(t, stem+"_roundtrip", format, encoding, login.Token, exported, 200)
				queryRows(t, stem+"_roundtrip")
				if analytics.starts.Load() != 0 {
					t.Fatal("native transfer started analytics sidecar")
				}
			})
		}
	}
	// PUT invokes the real Engine.Reinit, including the original source Locate.
	// A different private symlink name selects the SAME exact approved artifact.
	alias := filepath.Join(sourceHome, "reselected-clickhouse")
	if err := os.Symlink(selected, alias); err != nil {
		t.Fatal(err)
	}
	app.request(t, "PUT", "/api/v1/usage/config", login.Token, map[string]any{"enabled": false, "clickhouse_path": alias}, 200)
	status(alias)
	assertCaps()
	nativeCLIAppArtifactRows(t, nativeCLIAppDecode(t, download(t, "native_cli_app_jsoneachrow_identity_source", "JSONEachRow", "identity"), "identity"), "JSONEachRow", amounts)
	app.stop()
	if analytics.starts.Load() != 0 {
		t.Fatal("disabled analytics starter called during boot/Reinit/transfers/shutdown")
	}
}

func nativeCLIAppEncode(t *testing.T, data []byte, encoding string) []byte {
	t.Helper()
	if encoding == "identity" {
		return append([]byte(nil), data...)
	}
	var output bytes.Buffer
	var writer io.WriteCloser
	var err error
	if encoding == "gzip" {
		writer = gzip.NewWriter(&output)
	} else {
		writer, err = zstd.NewWriter(&output)
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err = writer.Write(data); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	return output.Bytes()
}
func nativeCLIAppDecode(t *testing.T, data []byte, encoding string) []byte {
	t.Helper()
	if encoding == "identity" {
		return data
	}
	var reader io.Reader
	var close func() error
	if encoding == "gzip" {
		r, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		reader, close = r, r.Close
	} else {
		r, err := zstd.NewReader(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		reader = r
		close = func() error { r.Close(); return nil }
	}
	defer close()
	out, err := io.ReadAll(io.LimitReader(reader, 8<<20+1))
	if err != nil || len(out) > 8<<20 {
		t.Fatal("bounded native fixture decode", err)
	}
	return out
}
func nativeCLIAppArtifactRows(t *testing.T, data []byte, format string, amounts []string) {
	t.Helper()
	if format == "CSVWithNames" {
		rows, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
		if err != nil || len(rows) != 7 || !reflect.DeepEqual(rows[0], []string{"n", "amount", "nullable", "note"}) {
			t.Fatalf("native CSV artifact rows%q err%v", data, err)
		}
		for i, row := range rows[1:] {
			if len(row) != 4 || row[0] != strconv.Itoa(i+1) || decimalCoefficient(t, row[1], 6) != decimalCoefficient(t, amounts[i], 6) || row[3] != "line,β\n"+strconv.Itoa(i) {
				t.Fatal("native CSV exact values", i, row)
			}
			if i%2 == 0 {
				if row[2] != `\N` {
					t.Fatal("native CSV null mask", i, row)
				}
			} else if decimalCoefficient(t, row[2], 6) != decimalCoefficient(t, amounts[i], 6) {
				t.Fatal("native CSV nullable precision", i, row)
			}
		}
		return
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	for i, amount := range amounts {
		var row map[string]any
		if err := decoder.Decode(&row); err != nil {
			t.Fatal(err)
		}
		value, ok := row["amount"].(string)
		if !ok || decimalCoefficient(t, value, 6) != decimalCoefficient(t, amount, 6) || row["n"] != json.Number(strconv.Itoa(i+1)) || row["note"] != "line,β\n"+strconv.Itoa(i) {
			t.Fatal("native JSON exact values", i, row)
		}
		if i%2 == 0 {
			if row["nullable"] != nil {
				t.Fatal("native JSON null mask", i, row)
			}
		} else {
			nullable, ok := row["nullable"].(string)
			if !ok || decimalCoefficient(t, nullable, 6) != decimalCoefficient(t, amount, 6) {
				t.Fatal("native JSON nullable precision", i, row)
			}
		}
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		t.Fatal("native JSON trailing rows", err)
	}
}
