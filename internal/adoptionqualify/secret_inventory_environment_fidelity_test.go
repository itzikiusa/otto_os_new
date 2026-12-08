package adoptionqualify

import (
	"context"
	"reflect"
	"testing"
)

// crates/otto-state/src/api_client.rs row_to_environment defaults an invalid
// Vec<String> document to an empty list. engine/env.rs loads its blob only
// when that decoded list is nonempty. Empty names remain valid string keys.
func TestSecretInventoryEnvironmentMatchesSourceDefaultEmpty(t *testing.T) {
	for _, raw := range []string{`{`, `{}`, `"name"`, `3`, `true`, `null`, `["A",17]`, `[null]`, `[]`, ` `} {
		t.Run(raw, func(t *testing.T) {
			db := inventoryDB(t)
			if _, err := db.Exec(`INSERT INTO api_environments VALUES('e',?)`, raw); err != nil {
				t.Fatal(err)
			}
			refs, d, e, err := CollectSecretReferences(context.Background(), db)
			if err != nil || len(refs) != 0 || d != 0 || e != 0 {
				t.Fatalf("source default-empty environment became a lookup/refusal: %v %d %d %v", refs, d, e, err)
			}
		})
	}
}
func TestSecretInventoryEnvironmentIncludesSourceUsedEmptyKey(t *testing.T) {
	db := inventoryDB(t)
	if _, err := db.Exec(`INSERT INTO api_environments VALUES('e','[""]')`); err != nil {
		t.Fatal(err)
	}
	refs, d, e, err := CollectSecretReferences(context.Background(), db)
	if err != nil || !reflect.DeepEqual(refs, []string{"otto.api.env.e"}) || d != 0 || e != 1 {
		t.Fatalf("source-used environment blob omitted: %v %d %d %v", refs, d, e, err)
	}
}
