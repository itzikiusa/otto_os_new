package state

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScratchesRewriteUpgradePreservesDraftAndArchive(t *testing.T) {
	ctx := context.Background()
	registry, err := migrations()
	if err != nil {
		t.Fatal(err)
	}
	if len(registry) != 207 || registry[202].version != 263 || registry[203].version != 264 {
		t.Fatal("expected the Threads 0263 prefix and the single Scratches append")
	}
	previous := registry[:203]
	for _, mode := range []string{"ordinary-open", "verified-rewrite"} {
		t.Run(mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "rewrite.db")
			before, err := openPools(ctx, path, false, func(ctx context.Context, db *sql.DB, path string) error {
				return bootstrapWithMigrations(ctx, db, path, previous)
			})
			if err != nil {
				t.Fatal(err)
			}
			_, err = before.Writer.Exec(`
				INSERT INTO users(id,username,password_hash,display_name,created_at)
					VALUES ('actor','actor','fixture','Actor','2026-12-06T00:00:00Z');
				INSERT INTO workspaces(id,name,root_path,created_at)
					VALUES ('workspace','Fixture','/fixture','2026-12-06T00:00:00Z');
				INSERT INTO agent_runtime_sessions(id,workspace_id,provider,title,cwd,created_by,created_at,last_active_at,native_thread_id)
					VALUES ('thread','workspace','codex','Thread','/fixture','actor','2026-12-06T00:00:00Z','2026-12-06T00:00:00Z','fixture-thread');
				INSERT INTO runtime_composer_drafts(user_id,workspace_id,session_id,revision,payload_json,updated_at)
					VALUES ('actor','workspace','thread',7,'{"text":"saved draft"}',1735689600);
				INSERT INTO workbench_blobs(hash,content,size) VALUES ('fixture-blob','SELECT 1',8);
				INSERT INTO workbench_docs(id,workspace_id,owner_id,name,content_hash,created_at,updated_at)
					VALUES ('archive','workspace','actor','Query','fixture-blob','2026-12-06T00:00:00Z','2026-12-06T00:00:00Z');`)
			if err != nil {
				before.Close()
				t.Fatal(err)
			}
			ledger := existingLedgerWitness(t, before.Reader)
			if err := before.Close(); err != nil {
				t.Fatal(err)
			}

			open := Open
			if mode == "verified-rewrite" {
				open = func(ctx context.Context, path string) (*Store, error) {
					return OpenExistingProfile(ctx, path, ExistingRewrite)
				}
			}
			upgraded, err := open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			updated := existingLedgerWitness(t, upgraded.Reader)
			if !strings.HasPrefix(updated, ledger+";") ||
				scalar(t, upgraded.Reader, "SELECT count(*) FROM _sqlx_migrations") != 207 ||
				scalar(t, upgraded.Reader, "SELECT count(*) FROM _sqlx_migrations WHERE version=264 AND success=1") != 1 ||
				scalar(t, upgraded.Reader, "SELECT count(*) FROM pragma_table_info('workbench_docs') WHERE name='exported_path'") != 1 {
				upgraded.Close()
				t.Fatal("upgrade changed the 0263 ledger prefix or missed the 0264 column and receipt")
			}
			if ok, err := upgraded.HasStructuredThreadDraftStorage(ctx); err != nil || !ok {
				upgraded.Close()
				t.Fatalf("composer draft admission regressed: %t %v", ok, err)
			}
			if scalar(t, upgraded.Reader, `SELECT count(*) FROM runtime_composer_drafts
				WHERE user_id='actor' AND workspace_id='workspace' AND session_id='thread'
				AND revision=7 AND payload_json='{"text":"saved draft"}' AND updated_at=1735689600`) != 1 ||
				scalar(t, upgraded.Reader, `SELECT count(*) FROM workbench_docs d JOIN workbench_blobs b ON b.hash=d.content_hash
				 WHERE d.id='archive' AND d.exported_path IS NULL AND b.content='SELECT 1'`) != 1 {
				upgraded.Close()
				t.Fatal("upgrade changed stored draft or archive data")
			}
			if err := upgraded.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			if got := existingLedgerWitness(t, reopened.Reader); got != updated {
				t.Fatal("reopen replayed 0264 or changed the preceding ledger")
			}
		})
	}
	t.Run("standalone-0263-refused-before-write", func(t *testing.T) {
		standalone := append([]migration(nil), registry[:202]...)
		oldScratch := registry[203]
		oldScratch.version = 263
		standalone = append(standalone, oldScratch)
		path := filepath.Join(t.TempDir(), "standalone.db")
		store, err := openPools(ctx, path, false, func(ctx context.Context, db *sql.DB, path string) error {
			return bootstrapWithMigrations(ctx, db, path, standalone)
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := OpenExistingProfile(ctx, path, ExistingRewrite); !errors.Is(err, errUnqualifiedExistingProfile) {
			if got != nil {
				got.Close()
			}
			t.Fatalf("isolated old 0263 Scratches ledger admitted as Threads: %v", err)
		}
		after, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(before, after) {
			t.Fatal("refused old 0263 ledger changed on disk", err)
		}
	})
}
