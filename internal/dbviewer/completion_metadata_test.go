package dbviewer

import (
	"otto/internal/dbdrivers/model"
	"reflect"
	"testing"
)

func TestMongoCompletionCollectionUsesSourceSlotsAndAliases(t *testing.T) {
	for _, tc := range []struct{ prefix, suffix, node, want string }{
		{"db.", "", "db:app/coll:fallback", ""},
		{"db.people.", "", "db:app/coll:fallback", ""},
		{"db.people.find({ na", "", "db:app/coll:fallback", "people"},
		{"SELECT p.na", " FROM people p", "db:app/coll:fallback", "people"},
		{"SELECT * FROM ", "", "db:app/coll:fallback", ""},
		{"SELECT na", "", "db:app/coll:fallback", "fallback"},
	} {
		t.Run(tc.prefix, func(t *testing.T) {
			got := mongoCompletionCollection(model.CompletionContext{Prefix: tc.prefix, Suffix: tc.suffix, Node: &tc.node})
			if tc.want == "" {
				if got != nil {
					t.Fatal(*got)
				}
			} else if got == nil || *got != tc.want {
				t.Fatal(got, tc.want)
			}
		})
	}
}
func TestMongoCompletionFieldsIndexOrderTypesAndNoValues(t *testing.T) {
	detail := model.NewObjectDetail("people", model.NodeCollection)
	detail.Indexes = []model.IndexDef{{Columns: []string{"_id", "email"}, Unique: true}, {Columns: []string{"email", "untyped"}}, {Columns: []string{"indexed"}}}
	detail.Extra = map[string]any{
		"sampled_fields":     map[string]any{"_id": "objectId", "email": "old", "z": "int", "bad": 42},
		"sampled_path_types": map[string]any{"email": "string", "a.nested": "bool", "indexed": "number"},
		"sampled_paths":      []any{"z", "missing", 42}, "sample": map[string]any{"private": "value"},
	}
	got := mongoCompletionFields(detail)
	want := []model.FieldSnap{{Name: "_id", Type: testPtr("objectId"), Rank: model.RankPK}, {Name: "email", Type: testPtr("string"), Rank: model.RankUnique}, {Name: "untyped", Rank: model.RankIndex}, {Name: "indexed", Type: testPtr("number"), Rank: model.RankIndex}, {Name: "a.nested", Type: testPtr("bool"), Rank: model.RankPlain}, {Name: "missing", Rank: model.RankPlain}, {Name: "z", Type: testPtr("int"), Rank: model.RankPlain}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v want %#v", got, want)
	}
	if got := mongoCompletionFields(model.NewObjectDetail("empty", model.NodeCollection)); got == nil || len(got) != 0 {
		t.Fatal(got)
	}
}
