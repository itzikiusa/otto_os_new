package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"otto/internal/access"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func TestMountedIDEScratches(t *testing.T) {
	for _, lineage := range []string{"fresh-Go", "adopted-release"} {
		t.Run(lineage, func(t *testing.T) {
			ctx := context.Background()
			home, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			base := filepath.Join(home, "fixture", "Scratches")
			override := base
			if lineage == "fresh-Go" {
				base = filepath.Join(home, "Otto", "Scratches")
				override = ""
			}
			configure := func(o *BootOptions) {
				o.Home = func() (string, bool) { return home, true }
				o.Environment = append(o.Environment, "OTTO_SCRATCHES_HOME="+override)
			}
			var f *bootFixture
			if lineage == "adopted-release" {
				f, _ = integratedExistingRelease(t, home, configure)
			} else {
				f = integrated(t, func(_ *state.Store, o *BootOptions) { configure(o) })
			}
			owner, ownToken := seedAccount(t, f, "scratch-alice", false)
			other, otherToken := seedAccount(t, f, "scratch-bob", false)
			viewer, viewToken := seedAccount(t, f, "scratch-viewer", false)
			denied, deniedToken := seedAccount(t, f, "scratch-denied", false)
			if err = os.MkdirAll(filepath.Dir(base), 0700); err != nil {
				t.Fatal(err)
			}
			ws := workspaces.New(f.store)
			shared, err := ws.Create(ctx, "Covering fixture workspace", filepath.Dir(base), viewer.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err = ws.SetMember(ctx, shared.ID, other.ID, workspaces.Editor); err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{owner.ID, other.ID} {
				if err = f.app.grants.SetGrants(ctx, id, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); err != nil {
					t.Fatal(err)
				}
			}
			if err = f.app.grants.SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.Agents, Capability: access.View}}); err != nil {
				t.Fatal(err)
			}
			do := func(method, route, token string, body any, want int) map[string]any {
				t.Helper()
				var payload string
				if body != nil {
					b, e := json.Marshal(body)
					if e != nil {
						t.Fatal(e)
					}
					payload = string(b)
				}
				w := call(t, f.app.handler, method, route, payload, token, nil)
				status(t, w, want)
				if want == http.StatusOK && method != http.MethodHead {
					return jsonBody(t, w)
				}
				return nil
			}
			const list, file = "/api/v1/scratches", "/api/v1/scratches/file"
			root := filepath.Join(base, owner.ID)
			first := do(http.MethodGet, list, ownToken, nil, 200)
			if first["root"] != root || len(first["files"].([]any)) != 0 {
				t.Fatalf("unexpected empty root: %v", first)
			}
			do(http.MethodGet, list, "", nil, 401)
			do(http.MethodGet, list, deniedToken, nil, 403)
			if _, err = os.Stat(filepath.Join(base, denied.ID)); !os.IsNotExist(err) {
				t.Fatalf("refused request touched scratch storage: %v", err)
			}
			do(http.MethodGet, list, viewToken, nil, 200)
			do(http.MethodPut, file, viewToken, map[string]string{"path": "write.md", "content": "denied"}, 403)
			// Seed archive rows after the first GET, as a predecessor may do
			// after a rollback. Only actual migrated tables are used.
			for _, row := range []struct {
				id, user, workspace, name, lang, folder, content string
				trashed bool
			}{
				{"a", owner.ID, "old-a", "Daily", "auto", "", "SELECT 1", false},
				{"b", owner.ID, "old-b", "Daily.sql", "sql", "", "SELECT 2", false},
				{"c", owner.ID, "old-b", "שלום", "md", "ops/../daily", "# here", false},
				{"d", owner.ID, "old-a", "discarded", "md", "", "# trash", true},
				{"e", other.ID, "old-a", "Bobs", "md", "", "# other", false},
				{"f", owner.ID, "old-b", "missing", "image", "", "missing-asset", false},
				{"g", owner.ID, "old-b", "Picture", "image", "", "owned-asset", false},
			} {
				hash := "fixture-" + row.id
				if _, err = f.store.Writer.ExecContext(ctx, "INSERT INTO workbench_blobs(hash,content,size) VALUES(?,?,?)", hash, row.content, len(row.content)); err != nil {
					t.Fatal(err)
				}
				var deleted any
				if row.trashed {
					deleted = "2025-01-02"
				}
				if _, err = f.store.Writer.ExecContext(ctx, `INSERT INTO workbench_docs(id,workspace_id,owner_id,name,language,folder,content_hash,created_at,updated_at,deleted_at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
					row.id, row.workspace, row.user, row.name, row.lang, row.folder, hash, "2025-01-01"+row.id, "2025-01-01", deleted); err != nil {
					t.Fatal(err)
				}
			}
			if _, err = f.store.Writer.ExecContext(ctx, `INSERT INTO workbench_assets(id,workspace_id,owner_id,mime,size,sha256,data,created_at)
				VALUES('owned-asset','old-b',?,'image/jpeg',3,'fixture-image',X'ff0102','2025-01-01')`, owner.ID); err != nil {
				t.Fatal(err)
			}
			imported := do(http.MethodGet, list, ownToken, nil, 200)["files"].([]any)
			if len(imported) != 4 {
				t.Fatalf("wrong export: %v", imported)
			}
			read := func(path, token string, want int) map[string]any {
				return do(http.MethodGet, file+"?"+url.Values{"path": {path}}.Encode(), token, nil, want)
			}
			if got := read("Daily.sql", ownToken, 200)["content"]; got != "SELECT 1" {
				t.Fatalf("oldest collision winner = %v", got)
			}
			if got := read("ops/daily/שלום.md", ownToken, 200)["content"]; got != "# here" {
				t.Fatalf("nested export = %v", got)
			}
			if got, err := os.ReadFile(filepath.Join(root, "Picture.jpg")); err != nil || string(got) != "\xff\x01\x02" {
				t.Fatalf("picture export = %x, %v", got, err)
			}
			read("Picture.jpg", ownToken, 400)
			read("Daily.sql", otherToken, 404)
			read("../"+owner.ID+"/Daily.sql", otherToken, 400)
			put := func(path, content, token string, want int) map[string]any {
				return do(http.MethodPut, file, token, map[string]string{"path": path, "content": content}, want)
			}
			if got := put("nested/notes.md", "draft\r\nשלום", ownToken, 200); got["created"] != true || got["path"] != "nested/notes.md" {
				t.Fatalf("new write: %v", got)
			}
			if got := put("nested/notes.md", "saved\r\nשלום", ownToken, 200); got["created"] != false {
				t.Fatalf("replace: %v", got)
			}
			if got := read("nested/notes.md", ownToken, 200)["content"]; got != "saved\r\nשלום" {
				t.Fatalf("saved exact bytes = %q", got)
			}
			filter := do(http.MethodGet, list+"?query=NOTES", ownToken, nil, 200)["files"].([]any)
			if len(filter) != 1 || filter[0].(map[string]any)["path"] != "nested/notes.md" {
				t.Fatalf("case-insensitive query: %v", filter)
			}
			ideRead := func(project, path, token string, want int) {
				do(http.MethodGet, "/api/v1/ide/fs/file?"+url.Values{"root": {project}, "path": {path}}.Encode(), token, nil, want)
			}
			ideRead(root, "Daily.sql", ownToken, 200)
			ideRead(root, "Daily.sql", otherToken, 403)
			ideRead(filepath.Dir(base), filepath.Join(root, "Daily.sql"), otherToken, 403)
			do(http.MethodGet, "/api/v1/fs/read?"+url.Values{"path": {filepath.Join(root, "Daily.sql")}}.Encode(), otherToken, nil, 403)
			do(http.MethodGet, "/api/v1/ide/fs/tree?"+url.Values{"root": {root}}.Encode(), ownToken, nil, 200)
			do(http.MethodGet, "/api/v1/ide/fs/tree?"+url.Values{"root": {base}}.Encode(), otherToken, nil, 403)
			mutate := func(op, path, token string, want int) {
				do(http.MethodPost, "/api/v1/ide/fs/mutate", token, map[string]any{
					"op": op, "path": path, "target": map[string]any{"kind": "local", "root": root},
					"local_history_enabled": true,
				}, want)
			}
			mutate("create_file", filepath.Join(root, "fresh.md"), ownToken, 200)
			ideRead(root, "fresh.md", ownToken, 200)
			empty := sha256.Sum256(nil)
			do(http.MethodPut, "/api/v1/ide/fs/file", ownToken, map[string]any{
				"target": map[string]any{"kind": "local", "root": root},
				"path": "fresh.md", "content": "# ordinary IDE Save\r\n", "expected_sha256": hex.EncodeToString(empty[:]),
			}, 200)
			if got := read("fresh.md", ownToken, 200)["content"]; got != "# ordinary IDE Save\r\n" {
				t.Fatalf("ordinary IDE Save did not persist exact bytes: %q", got)
			}
			mutate("delete", filepath.Join(root, "Daily (2).sql"), otherToken, 403)
			mutate("delete", filepath.Join(root, "Daily (2).sql"), ownToken, 200)
			read("Daily (2).sql", ownToken, 404)
			mutate("delete", filepath.Join(root, "nested"), ownToken, 200)
			read("nested/notes.md", ownToken, 404)
			if err = os.Symlink(filepath.Join(base, other.ID), filepath.Join(root, "outside")); err != nil {
				t.Fatal(err)
			}
			put("outside/Bobs.md", "foreign", ownToken, 400)
			read("outside/Bobs.md", ownToken, 400)
			if got := read("Bobs.md", otherToken, 200)["content"]; got != "# other" {
				t.Fatalf("foreign scratch changed: %q", got)
			}
			bucket := sha256.Sum256([]byte(root))
			storage, err := ownedStateDirectory(ctx, f.store)
			if err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(storage, "ide-local-history", hex.EncodeToString(bucket[:8]), "index.json"))
			if err != nil {
				t.Fatal(err)
			}
			var history struct {
				Entries []struct {
					Path  string `json:"rel_path"`
					Event string `json:"event_kind"`
					Hash  string `json:"sha256"`
				} `json:"entries"`
			}
			if err = json.Unmarshal(data, &history); err != nil {
				t.Fatal(err)
			}
			draft, saved := sha256.Sum256([]byte("draft\r\nשלום")), sha256.Sum256([]byte("saved\r\nשלום"))
			var notes []string
			for _, entry := range history.Entries {
				if entry.Path == "nested/notes.md" {
					notes = append(notes, entry.Event+":"+entry.Hash)
				}
			}
			if len(notes) != 3 || notes[0] != "saved:"+hex.EncodeToString(draft[:]) ||
				notes[1] != "saved:"+hex.EncodeToString(saved[:]) || notes[2] != "deleted:"+hex.EncodeToString(saved[:]) {
				t.Fatalf("wrong saved/deleted Scratch history: %v", notes)
			}
			historyURL := func(route, project string, fields url.Values) string {
				fields.Set("root", project)
				return "/api/v1/ide/history/" + route + "?" + fields.Encode()
			}
			deletedPath := filepath.Join(root, "nested", "notes.md")
			historyList := historyURL("list", root, url.Values{
				"path": {deletedPath}, "q": {" SAVED "}, "include_deleted": {"true"}, "limit": {"1"},
			})
			do(http.MethodGet, historyList, "", nil, 401)
			do(http.MethodGet, historyList, viewToken, nil, 403)
			do(http.MethodGet, historyList, otherToken, nil, 403)
			entries := do(http.MethodGet, historyList, ownToken, nil, 200)["entries"].([]any)
			if len(entries) != 1 {
				t.Fatalf("owned deleted entry search: %v", entries)
			}
			item := entries[0].(map[string]any)
			if item["path"] != deletedPath || item["root"] != root || item["event_kind"] != "deleted" ||
				item["sha256"] != hex.EncodeToString(saved[:]) || item["seq"] != nil {
				t.Fatalf("unexpected entry DTO: %v", item)
			}
			id := item["id"].(string)
			entryURL := func(project string) string {
				return historyURL("entry", project, url.Values{"id": {id}})
			}
			do(http.MethodGet, entryURL(root), otherToken, nil, 403)
			do(http.MethodGet, entryURL(filepath.Join(base, other.ID)), otherToken, nil, 404)
			detail := do(http.MethodGet, entryURL(root), ownToken, nil, 200)
			if detail["content"] != "saved\r\nשלום" || detail["current_exists"] != false || detail["current_content"] != nil {
				t.Fatalf("deleted Local History body mismatch: %v", detail)
			}
			withoutDeleted := historyURL("list", root, url.Values{"path": {"nested/notes.md"}, "include_deleted": {"false"}})
			for _, raw := range do(http.MethodGet, withoutDeleted, ownToken, nil, 200)["entries"].([]any) {
				if raw.(map[string]any)["event_kind"] == "deleted" {
					t.Fatalf("include_deleted=false returned %v", raw)
				}
			}
			if err := os.Mkdir(filepath.Dir(deletedPath), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(base, other.ID, "Bobs.md"), deletedPath); err != nil {
				t.Fatal(err)
			}
			do(http.MethodGet, entryURL(root), ownToken, nil, 403)
			if err := os.Remove(deletedPath); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(deletedPath, []byte("new current\r\n"), 0600); err != nil {
				t.Fatal(err)
			}
			detail = do(http.MethodGet, entryURL(root), ownToken, nil, 200)
			if detail["content"] != "saved\r\nשלום" || detail["current_exists"] != true || detail["current_content"] != "new current\r\n" {
				t.Fatalf("owned historical/current compare mismatch: %v", detail)
			}
			if lineage == "adopted-release" {
				oldPath := filepath.Join(root, "legacy-only.md")
				oldURL := historyURL("list", root, url.Values{"path": {oldPath}, "q": {"predecessor only"}})
				bucket := filepath.Join(storage, "ide-local-history", hex.EncodeToString(bucket[:8]))
				const prior = "predecessor only\r\nשלום"
				digest := sha256.Sum256([]byte(prior))
				hash := hex.EncodeToString(digest[:])
				if err := os.WriteFile(filepath.Join(bucket, "blobs", hash+".blob"), []byte(prior), 0600); err != nil {
					t.Fatal(err)
				}
				var index struct {
					Next uint64            `json:"next_seq"`
					Rows []json.RawMessage `json:"entries"`
				}
				if err := json.Unmarshal(data, &index); err != nil {
					t.Fatal(err)
				}
				for i, id := range []string{"prior-saved", "prior-deleted"} {
					row, err := json.Marshal(map[string]any{
						"id": id, "seq": index.Next + 1, "root": root, "path": oldPath, "rel_path": "legacy-only.md",
						"event_kind": []string{"saved", "deleted"}[i], "label": "Legacy event",
						"sha256": hash, "timestamp_ms": 1740960000000, "size_bytes": len(prior),
					})
					if err != nil {
						t.Fatal(err)
					}
					index.Rows = append(index.Rows, row)
					index.Next++
				}
				withPrior, err := json.Marshal(index)
				if err != nil {
					t.Fatal(err)
				}
				indexPath := filepath.Join(bucket, "index.json")
				if err = os.WriteFile(indexPath, withPrior, 0600); err != nil {
					t.Fatal(err)
				}
				priorRows := do(http.MethodGet, oldURL, ownToken, nil, 200)["entries"].([]any)
				if len(priorRows) != 2 || priorRows[0].(map[string]any)["id"] != "prior-deleted" ||
					priorRows[1].(map[string]any)["id"] != "prior-saved" {
					t.Fatalf("adopted same-timestamp sequence order: %v", priorRows)
				}
				got := do(http.MethodGet, historyURL("entry", root, url.Values{"id": {"prior-deleted"}}), ownToken, nil, 200)
				if got["content"] != prior || got["current_exists"] != false || got["current_content"] != nil {
					t.Fatalf("adopted deleted row bytes: %v", got)
				}
				if disk, err := os.ReadFile(indexPath); err != nil || string(disk) != string(withPrior) {
					t.Fatalf("GET changed predecessor index: %v", err)
				}
			}
			const restore = "/api/v1/ide/history/restore"
			restoreBody := map[string]string{"root": root, "id": id}
			do(http.MethodPost, restore, otherToken, restoreBody, 403)
			do(http.MethodPost, restore, viewToken, restoreBody, 403)
			// Revert the existing file to the saved bytes without changing mode.
			if err := os.Chmod(deletedPath, 0640); err != nil {
				t.Fatal(err)
			}
			reverted := do(http.MethodPost, restore, ownToken, restoreBody, 200)
			if reverted["path"] != deletedPath || reverted["ok"] != true || reverted["recreated"] != false ||
				reverted["content"] != "saved\r\nשלום" {
				t.Fatalf("ordinary revert: %v", reverted)
			}
			if info, err := os.Stat(deletedPath); err != nil || info.Mode().Perm() != 0640 {
				t.Fatalf("ordinary revert lost file mode: %v, %v", info, err)
			}
			if err := os.Remove(deletedPath); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(filepath.Dir(deletedPath)); err != nil {
				t.Fatal(err)
			}
			recreated := do(http.MethodPost, restore, ownToken, map[string]any{
				"target": map[string]string{"kind": "local", "root": root}, "id": id,
			}, 200)
			if recreated["path"] != deletedPath || recreated["ok"] != true || recreated["recreated"] != true {
				t.Fatalf("ordinary recreate: %v", recreated)
			}
			if disk, err := os.ReadFile(deletedPath); err != nil || string(disk) != "saved\r\nשלום" {
				t.Fatalf("restored rooted bytes mismatch: %q, %v", disk, err)
			}
			afterRestore := historyURL("list", root, url.Values{"path": {deletedPath}})
			kinds := map[string]bool{}
			for _, raw := range do(http.MethodGet, afterRestore, ownToken, nil, 200)["entries"].([]any) {
				entry := raw.(map[string]any)
				kinds[entry["event_kind"].(string)] = true
			}
			if !kinds["restored"] || !kinds["external"] {
				t.Fatalf("restore timeline missing preserved prior and restored events: %v", kinds)
			}
			bulk := filepath.Join(root, "retention-fixture")
			for _, folder := range []string{".git", "node_modules", "target", ".otto-local-history"} {
				if err := os.MkdirAll(filepath.Join(bulk, folder), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(bulk, folder, "excluded.txt"), []byte("never retain this fixture\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			for _, name := range []string{"ordinary.txt", ".DS_Store"} {
				if err := os.WriteFile(filepath.Join(bulk, name), []byte("direct fixture text\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			mutate("delete", bulk, ownToken, 200)
			if _, err := os.Stat(bulk); !os.IsNotExist(err) {
				t.Fatalf("confirmed folder Delete left its private fixture tree: %v", err)
			}
			folderHistory := historyURL("list", root, url.Values{"path": {bulk}})
			snapshots := do(http.MethodGet, folderHistory, ownToken, nil, 200)["entries"].([]any)
			if len(snapshots) != 1 || snapshots[0].(map[string]any)["rel_path"] != "retention-fixture/ordinary.txt" {
				t.Fatalf("directory Delete retained excluded metadata or skipped source content: %v", snapshots)
			}
			var archived int
			if err = f.store.Reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM workbench_docs").Scan(&archived); err != nil || archived != 7 {
				t.Fatalf("archive changed: %d, %v", archived, err)
			}
		})
	}
}
