//go:build otto_clickhouse_interop

package engineintegration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"otto/internal/connectionsrepo"
)

// Root-controlled browser fixture, deliberately excluded from ordinary test
// filters. Reuses the real-server/profile isolation and public route helpers;
// it remains alive until its nonce-specific stop marker is written.
func TestClickHouseUIFixture(t *testing.T) {
	fixture := newInterop(t)
	root := required(t, "OTTO_CH_INTEROP_ROOT")
	ready := required(t, "OTTO_CH_UI_FIXTURE_READY")
	if ready != filepath.Join(root, "ui-ready.json") {
		t.Fatal("ready marker must be inside the owned fixture root")
	}
	seedPath := required(t, "OTTO_CH_UI_SEED_SQL")
	if !filepath.IsAbs(seedPath) || filepath.Base(seedPath) != "01-seed.sql" {
		t.Fatal("explicit existing seed SQL is required")
	}
	seed, e := os.ReadFile(seedPath)
	if e != nil {
		t.Fatal(e)
	}
	// The trusted source seed contains semicolons inside comments. Delegate all
	// SQL framing to the same explicitly selected official ClickHouse binary;
	// never split source text or fall back to an installed client/config.
	clientBinary := required(t, "OTTO_CH_UI_CLICKHOUSE_BINARY")
	if !filepath.IsAbs(clientBinary) {
		t.Fatal("explicit ClickHouse client binary must be absolute")
	}
	info, err := os.Stat(clientBinary)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
		t.Fatal("explicit ClickHouse client binary unavailable")
	}
	if required(t, "OTTO_CH_UI_NATIVE_PORT") != strconv.Itoa(fixture.owner.NativePort) {
		t.Fatal("explicit client port differs from owned server")
	}
	clientConfig := filepath.Join(root, "seed-client.xml")
	if err = os.WriteFile(clientConfig, []byte("<config/>\n"), 0600); err != nil {
		t.Fatal(err)
	}
	clientLog, err := os.OpenFile(filepath.Join(root, "seed-client.log"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	command := exec.CommandContext(ctx, clientBinary, "client", "--config-file", clientConfig, "--host", "127.0.0.1", "--port", strconv.Itoa(fixture.owner.NativePort), "--user", "default", "--database", "default", "--multiquery")
	command.Dir = root
	command.Env = []string{"HOME=" + filepath.Join(root, "home"), "USERPROFILE=" + filepath.Join(root, "home"), "TMPDIR=" + filepath.Join(root, "tmp"), "PATH=/usr/bin:/bin", "LANG=C"}
	command.Stdin = bytes.NewReader([]byte(strings.ReplaceAll(string(seed), "analytics", fixture.owner.Database)))
	command.Stdout, command.Stderr = clientLog, clientLog
	err = command.Run()
	cancel()
	closeErr := clientLog.Close()
	if err != nil {
		t.Fatalf("explicit official client seed failed (%v); inspect owned seed-client.log", err)
	}
	if closeErr != nil {
		t.Fatal(closeErr)
	}

	source := tableName(fixture.owner.Database, "events")
	target := tableName(fixture.owner.Database, "events_import")
	fixture.post(t, "CREATE TABLE "+target+" AS "+source+" ENGINE=Memory", nil)
	upload := fixture.post(t, "SELECT * FROM "+source+" ORDER BY event_id FORMAT CSVWithNames", nil, map[string]string{"session_timezone": "UTC"})
	uploadPath := filepath.Join(root, "events-upload.csv")
	if e = os.WriteFile(uploadPath, upload, 0600); e != nil {
		t.Fatal(e)
	}
	app := newDaemonInteropApp(t, fixture)
	defer app.stop()
	var login struct {
		Token string `json:"token"`
		User  struct {
			ID     string `json:"id"`
			IsRoot bool   `json:"is_root"`
		} `json:"user"`
	}
	daemonInteropJSON(t, app.request(t, "POST", "/api/v1/onboarding/root", "", map[string]any{"password": "private browser fixture " + fixture.owner.Nonce, "display_name": "Transfer fixture"}, 200), &login)
	if login.Token == "" || !login.User.IsRoot {
		t.Fatal("actual onboarding must issue an owned root credential")
	}
	var workspace struct {
		ID string `json:"id"`
	}
	daemonInteropJSON(t, app.request(t, "POST", "/api/v1/workspaces", login.Token, map[string]any{"name": "ClickHouse transfer fixture", "root_path": filepath.Join(app.config.DataDir, "private-workspace")}, 200), &workspace)
	var connection connectionsrepo.Connection
	payload := map[string]any{"name": "Private ClickHouse transfer fixture", "kind": "clickhouse", "params": map[string]any{"host": "127.0.0.1", "port": fixture.owner.HTTPPort, "user": "default", "database": fixture.owner.Database, "transport": "http", "timezone": "UTC", "tls": map[string]any{"mode": "disabled", "verify": true}}, "secret": nil, "first_command": nil, "environment": "dev", "read_only": false}
	daemonInteropJSON(t, app.request(t, "POST", "/api/v1/workspaces/"+workspace.ID+"/connections", login.Token, payload, 200), &connection)
	if workspace.ID == "" || connection.ID == "" {
		t.Fatal("actual fixture workspace and connection required")
	}
	assertDaemonInteropEnforcedOwner(t, app, connection.ID, login.User.ID)
	statement := "SELECT event_id,event_type,user_id,path,ts,revenue_cents FROM " + source + " ORDER BY event_id"
	app.request(t, "POST", "/api/v1/connections/"+connection.ID+"/db/query", login.Token, map[string]any{"statement": statement, "node": "db:" + fixture.owner.Database, "max_rows": 100}, 200)
	// The marker is sensitive fixture control data; never print or place it in
	// the checkout. Browser automation reads it privately before injecting auth.
	marker := map[string]any{"schema": 1, "nonce": fixture.owner.Nonce, "daemon_url": app.base, "ui_url": required(t, "OTTO_CH_UI_URL"), "token": login.Token, "user_id": login.User.ID, "workspace_id": workspace.ID, "connection_id": connection.ID, "connection_name": connection.Name, "database": fixture.owner.Database, "source_table": "events", "target_table": "events_import", "statement": statement, "session_timezone": "UTC", "upload_path": uploadPath, "profile": app.config.DataDir, "stop_file": filepath.Join(root, "stop.json"), "storage": map[string]string{"otto_base": app.base, "otto_token": login.Token, "otto_workspace": workspace.ID, "otto_db_open": fmt.Sprintf(`{"open":[%q],"selected":%q}`, connection.ID, connection.ID)}}
	raw, e := json.MarshalIndent(marker, "", "  ")
	if e != nil {
		t.Fatal(e)
	}
	temp := ready + ".new"
	if e = os.WriteFile(temp, append(raw, '\n'), 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.Rename(temp, ready); e != nil {
		t.Fatal(e)
	}
	t.Log("private ready marker written; waiting for nonce-specific stop file")
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for range ticker.C {
		raw, e := os.ReadFile(filepath.Join(root, "stop.json"))
		if os.IsNotExist(e) {
			continue
		}
		if e != nil {
			t.Fatal(e)
		}
		var stop struct {
			Nonce string `json:"nonce"`
		}
		if json.Unmarshal(raw, &stop) != nil || stop.Nonce != fixture.owner.Nonce {
			t.Fatal("stop marker ownership mismatch")
		}
		return
	}
}
