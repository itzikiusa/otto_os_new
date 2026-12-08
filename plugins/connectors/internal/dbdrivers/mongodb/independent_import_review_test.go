package mongodb

import (
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/importer"
	"testing"
)

// Pinned mongodb.rs:3122 delegates $minKey/$maxKey to serde_json::from_value;
// bson2.15 de/serde.rs:456/464 asks next_value::<u8>(), rejecting materialized
// float1.0. It must not become integral1 through Go's JSON serializer.
func TestReviewFreshImportEJSONRetainsFloatKind(t *testing.T) {
	for _, key := range []string{"$minKey", "$maxKey"} {
		table, e := importer.ParseRows(importer.JSON, []byte(`[{"v":{"`+key+`":1.0}}]`))
		if e != nil {
			t.Fatal(e)
		}
		if got, e := jsonToBSON(table.Rows[0][0]); e == nil {
			t.Errorf("fresh f64 %s accepted as%T (%v); source u8rejects", key, got, got)
		}
		table, e = importer.ParseRows(importer.JSON, []byte(`[{"v":{"`+key+`":1}}]`))
		if e != nil {
			t.Fatal(e)
		}
		if _, e = jsonToBSON(table.Rows[0][0]); e != nil {
			t.Errorf("source integral1 positivecontrol %s: %v", key, e)
		}
	}
}
