package adoptionqualify

import (
	"context"
	"database/sql"
	_ "github.com/mattn/go-sqlite3"
	"reflect"
	"testing"
)

func inventoryDB(t *testing.T) *sql.DB {
	t.Helper()
	db, e := sql.Open("sqlite3", ":memory:")
	if e != nil {
		t.Fatal(e)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	for _, q := range []string{
		`CREATE TABLE connections(secret_ref TEXT)`, `CREATE TABLE git_accounts(token_ref TEXT)`, `CREATE TABLE issue_accounts(token_ref TEXT)`, `CREATE TABLE workspace_integrations(bot_token_ref TEXT,app_token_ref TEXT)`, `CREATE TABLE broker_clusters(secret_ref TEXT,sr_secret_ref TEXT)`, `CREATE TABLE email_senders(secret_ref TEXT)`, `CREATE TABLE mcp_servers(secret_ref TEXT)`, `CREATE TABLE aws_accounts(secret_ref TEXT)`, `CREATE TABLE web_logins(secret_ref TEXT)`, `CREATE TABLE browser_credentials(keychain_ref TEXT)`, `CREATE TABLE api_requests(id TEXT,auth_json TEXT)`, `CREATE TABLE api_environments(id TEXT,secret_keys_json TEXT)`} {
		if _, e = db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	return db
}
func TestSecretInventoryCountsOccurrencesAndDeduplicatesActualReferences(t *testing.T) {
	db := inventoryDB(t)
	for _, q := range []string{`INSERT INTO connections VALUES('same'),('same'),(NULL),('')`, `INSERT INTO workspace_integrations VALUES('bot','same')`, `INSERT INTO api_requests VALUES('r','{"type":"bearer","token":{"$secret":"otto.api.request.r"}}')`, `INSERT INTO api_environments VALUES('e','["A","B"]')`} {
		if _, e := db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	refs, d, e, err := CollectSecretReferences(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"bot", "otto.api.env.e", "otto.api.request.r", "same"}
	if !reflect.DeepEqual(refs, want) || d != 4 || e != 2 {
		t.Fatalf("refs/counts %v %d %d", refs, d, e)
	}
}
func TestSecretInventoryRefusesMalformedAndForeignEmbeddedMarkers(t *testing.T) {
	for _, raw := range []string{`{`, `{"type":"bearer","token":{"$secret":"foreign"}}`, `{"type":"bearer","token":{"$secret":""}}`} {
		t.Run(raw, func(t *testing.T) {
			db := inventoryDB(t)
			db.Exec(`INSERT INTO api_requests VALUES('r',?)`, raw)
			if _, _, _, err := CollectSecretReferences(context.Background(), db); err == nil {
				t.Fatal("malformed/foreign marker accepted")
			}
		})
	}
}
func TestSecretInventoryMissingFixedSchemaFailsClosed(t *testing.T) {
	db := inventoryDB(t)
	db.Exec(`DROP TABLE browser_credentials`)
	if _, _, _, err := CollectSecretReferences(context.Background(), db); err == nil {
		t.Fatal("missing fixed inventory source accepted")
	}
}
func TestSecretInventoryCanceledContextHasNoPartialAuthority(t *testing.T) {
	db := inventoryDB(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	refs, d, e, err := CollectSecretReferences(ctx, db)
	if err == nil || len(refs) != 0 || d != 0 || e != 0 {
		t.Fatal("canceled inventory returned authority")
	}
}
