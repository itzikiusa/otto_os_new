package adoptionqualify

import (
	"context"
	"reflect"
	"testing"
)

// Rust secrets.rs marker_ref + resolve_auth_markers and Go MarkerRef +
// Executor.resolveAuth examine immediate auth members only. These JSON values
// are valid persisted auth and trigger no secret lookup in either implementation.
func TestSecretInventoryPreservesSourceIgnoredAuthShapes(t *testing.T) {
	for name, raw := range map[string]string{
		"nested-foreign":      `{"type":"none","metadata":{"nested":{"$secret":"foreign"}}}`,
		"array-foreign":       `{"type":"none","metadata":[{"$secret":"foreign"}]}`,
		"nested-own":          `{"type":"none","metadata":{"nested":{"$secret":"otto.api.request.r"}}}`,
		"extra-marker-fields": `{"token":{"$secret":"foreign","metadata":true}}`,
		"nonstring-marker":    `{"token":{"$secret":17}}`,
		"root-marker":         `{"$secret":"foreign"}`,
		"auth-array":          `[{"$secret":"foreign"}]`,
		"auth-string":         `"plain-auth"`, "auth-number": `3`, "auth-bool": `true`, "auth-null": `null`,
	} {
		t.Run(name, func(t *testing.T) {
			db := inventoryDB(t)
			if _, err := db.Exec(`INSERT INTO api_requests VALUES('r',?)`, raw); err != nil {
				t.Fatal(err)
			}
			refs, d, e, err := CollectSecretReferences(context.Background(), db)
			if err != nil || len(refs) != 0 || d != 0 || e != 0 {
				t.Fatalf("source-ignored valid auth changed admission: refs=%v direct=%d embedded=%d err=%v", refs, d, e, err)
			}
		})
	}
}
func TestSecretInventoryIncludesUnknownImmediateAuthMembersUsedBySource(t *testing.T) {
	db := inventoryDB(t)
	if _, err := db.Exec(`INSERT INTO api_requests VALUES('r','{"type":"none","unknown":{"$secret":"otto.api.request.r"}}')`); err != nil {
		t.Fatal(err)
	}
	refs, d, e, err := CollectSecretReferences(context.Background(), db)
	if err != nil || !reflect.DeepEqual(refs, []string{"otto.api.request.r"}) || d != 0 || e != 1 {
		t.Fatalf("immediate source marker was not inventoried: %v %d %d %v", refs, d, e, err)
	}
}

// Ordinary source execution may use another request's marker after proving its
// workspace. Saved-step execution has a narrower own-ID check; inventory must
// include references actually used by the ordinary execution path as well.
func TestSecretInventoryIncludesActualSameWorkspaceRequestReferences(t *testing.T) {
	db := inventoryDB(t)
	for _, q := range []string{`ALTER TABLE api_requests ADD COLUMN workspace_id TEXT`, `INSERT INTO api_requests(id,auth_json,workspace_id)VALUES('r','{"type":"none","unknown":{"$secret":"otto.api.request.other"}}','w')`, `INSERT INTO api_requests(id,auth_json,workspace_id)VALUES('other','{}','w')`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	refs, d, e, err := CollectSecretReferences(context.Background(), db)
	if err != nil || !reflect.DeepEqual(refs, []string{"otto.api.request.other"}) || d != 0 || e != 1 {
		t.Fatalf("source-used workspace reference omitted: %v %d %d %v", refs, d, e, err)
	}
}
func TestSecretInventoryRejectsActuallyUsedForeignWorkspaceAndMissingRequests(t *testing.T) {
	for _, otherWorkspace := range []string{"other-workspace", "missing"} {
		t.Run(otherWorkspace, func(t *testing.T) {
			db := inventoryDB(t)
			db.Exec(`ALTER TABLE api_requests ADD COLUMN workspace_id TEXT`)
			db.Exec(`INSERT INTO api_requests(id,auth_json,workspace_id)VALUES('r','{"token":{"$secret":"otto.api.request.other"}}','w')`)
			if otherWorkspace != "missing" {
				db.Exec(`INSERT INTO api_requests(id,auth_json,workspace_id)VALUES('other','{}',?)`, otherWorkspace)
			}
			refs, d, e, err := CollectSecretReferences(context.Background(), db)
			if err == nil || len(refs) != 0 || d != 0 || e != 0 {
				t.Fatal("source-rejected marker became partial inventory authority")
			}
		})
	}
}
