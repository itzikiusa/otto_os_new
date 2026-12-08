package daemon

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"otto/internal/auth"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/vault"
)

func TestSavedReleaseVaultBacklinksPaging(t *testing.T) {
	ctx := context.Background()
	profile, notes := t.TempDir(), t.TempDir()
	path := filepath.Join(profile, "otto.db")
	const stamp = "2025-12-01T00:00:00Z"
	ledger := seedMCPReleaseProfile(t, path, func(tx *sql.Tx) error {
		for _, stmt := range []struct {
			text string
			args []any
		}{
			{`INSERT INTO users(id,username,password_hash,display_name,created_at)
			 VALUES('reader','reader','disabled','Reader',?),('outside','outside','disabled','Outside',?)`, []any{stamp, stamp}},
			{`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('saved','Saved',?,?)`, []any{notes, stamp}},
			{`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('saved','reader','viewer')`, nil},
			{`INSERT INTO user_feature_grants(user_id,feature,capability) VALUES('reader','product','view'),('outside','product','view')`, nil},
			{`INSERT INTO vaults(id,ws_id,name,root_path,created_at,last_scan_at) VALUES(7,'saved','Saved Vault',?,?,?)`,
				[]any{notes, stamp, time.Now().UTC().Format(time.RFC3339Nano)}},
		} {
			if _, err := tx.ExecContext(ctx, stmt.text, stmt.args...); err != nil {
				return err
			}
		}
		writeNote := func(name, title, body string) error {
			file := filepath.Join(notes, name)
			if err := os.WriteFile(file, []byte(body), 0600); err != nil {
				return err
			}
			info, err := os.Stat(file)
			if err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO vault_notes(vault_id,path,title,size,mtime_ns,hash)
				VALUES(7,?,?,?,?,?)`, name, title, info.Size(), info.ModTime().UnixNano(), fmt.Sprintf("%x", sha256.Sum256([]byte(body))))
			return err
		}
		if err := writeNote("target.md", "Target", "# Target\n## Details\n"); err != nil {
			return err
		}
		for i := 0; i < 105; i++ {
			name, title := fmt.Sprintf("source-%03d.md", i), fmt.Sprintf("Saved %03d", i)
			line := fmt.Sprintf("Saved %03d refers to [[target#Details]].", i)
			if i == 99 {
				line += " Again [[target]]. Also [details](target.md#Details)."
			}
			if err := writeNote(name, title, "# "+title+"\n"+line+"\n"); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO vault_links(vault_id,src_path,raw_target,dst_path,kind,anchor,pos)
				VALUES(7,?,'target','target.md','wiki','Details',0)`, name); err != nil {
				return err
			}
			if i == 99 {
				if _, err := tx.ExecContext(ctx, `INSERT INTO vault_links(vault_id,src_path,raw_target,dst_path,kind,anchor,pos)
					VALUES(7,?,'target','target.md','wiki',NULL,1),(7,?,'target.md','target.md','md','Details',2)`, name, name); err != nil {
					return err
				}
			}
		}
		return nil
	})
	lock, err := acquireProfile(profile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Close() })
	store, err := state.OpenExistingProfile(ctx, path, state.ExistingRelease0710)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	opts := privateFixtureBootOptions(t)
	opts.apiOrigin = "http://127.0.0.1:1"
	opts.Secrets = secrets.NewFileStore(t.TempDir())
	app, err := newApplication(ctx, store, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	reader, err := auth.New(store).Issue(ctx, "reader")
	if err != nil {
		t.Fatal(err)
	}
	outside, err := auth.New(store).Issue(ctx, "outside")
	if err != nil {
		t.Fatal(err)
	}

	const route = "/api/v1/workspaces/saved/vault/vaults/7/backlinks?path=target.md"
	page := func(query string, offset, limit uint64, count int) []vault.Backlink {
		t.Helper()
		response := call(t, app.handler, http.MethodGet, route+"&with_total=true"+query, "", reader, nil)
		status(t, response, http.StatusOK)
		var body struct {
			Backlinks []vault.Backlink `json:"backlinks"`
			Total     uint64           `json:"total"`
			Offset    uint64           `json:"offset"`
			Limit     uint64           `json:"limit"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatalf("mounted response was not a backlink page: %v", err)
		}
		if body.Backlinks == nil || len(body.Backlinks) != count || body.Total != 106 || body.Offset != offset || body.Limit != limit {
			t.Fatalf("got count=%d total=%d offset=%d limit=%d, want %d, 106, %d, %d",
				len(body.Backlinks), body.Total, body.Offset, body.Limit, count, offset, limit)
		}
		return body.Backlinks
	}
	first := page("", 0, 100, 100)
	if first[99].Path != "source-099.md" || first[99].Kind != "md" {
		t.Fatalf("first page boundary = %+v", first[99])
	}
	next := page("&offset=100&limit=2", 100, 2, 2)
	if next[0].Path != "source-099.md" || next[0].Kind != "wiki" ||
		next[0].Context != "Saved 099 refers to [[target#Details]]. Again [[target]]. Also [details](target.md#Details)." ||
		next[1].Path != "source-100.md" || next[1].Title != "Saved 100" || next[1].Context != "Saved 100 refers to [[target#Details]]." {
		t.Fatalf("next page context/order = %+v", next)
	}
	page("&limit=18446744073709551615", 0, 200, 106)
	page("&offset=18446744073709551615&limit=0", ^uint64(0), 100, 0)
	bare := call(t, app.handler, http.MethodGet, route+"&offset=105&limit=3", "", reader, nil)
	status(t, bare, http.StatusOK)
	var rows []vault.Backlink
	if err := json.Unmarshal(bare.Body.Bytes(), &rows); err != nil || len(rows) != 1 || rows[0].Path != "source-104.md" ||
		bare.Header().Get("x-otto-total") != "106" {
		t.Fatalf("bare page payload/header = %s %v (%v)", bare.Body, bare.Header(), err)
	}
	legacy := call(t, app.handler, http.MethodGet, route+"&context_offset=100&context_limit=1", "", reader, nil)
	status(t, legacy, http.StatusOK)
	if err := json.Unmarshal(legacy.Body.Bytes(), &rows); err != nil || len(rows) != 106 ||
		rows[99].Context != "" || rows[100].Context == "" || rows[101].Context != "" {
		t.Fatal("legacy context window no longer works", err)
	}

	head := call(t, app.handler, http.MethodHead, route, "", reader, nil)
	status(t, head, http.StatusOK)
	if head.Body.Len() != 0 || head.Header().Get("x-otto-total") != "106" {
		t.Fatalf("HEAD body length %d, headers %v", head.Body.Len(), head.Header())
	}
	status(t, call(t, app.handler, http.MethodGet, route+"&with_total=true", "", "", nil), http.StatusUnauthorized)
	status(t, call(t, app.handler, http.MethodGet, route+"&with_total=true", "", outside, nil), http.StatusForbidden)
	status(t, call(t, app.handler, http.MethodGet, route+"&limit=-1", "", reader, nil), http.StatusBadRequest)
	status(t, call(t, app.handler, http.MethodGet, route+"&with_total=yes", "", reader, nil), http.StatusBadRequest)
	if got := mcpReleaseLedgerWitness(t, store.Reader); got != ledger {
		t.Fatal("backlink reads changed preceding release ledger")
	}
}
