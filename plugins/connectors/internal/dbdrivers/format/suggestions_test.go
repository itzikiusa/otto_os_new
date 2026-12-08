package format

import (
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"reflect"
	"testing"
)

func TestSnapshotSuggestionsPreferMentionedTableAndDeduplicate(t *testing.T) {
	snap := model.SchemaSnapshot{Objects: []model.ObjectSnap{{Name: "users", Fields: []model.FieldSnap{{Name: "nmae"}, {Name: "name"}}}, {Name: "other", Fields: []model.FieldSnap{{Name: "nme"}, {Name: "name"}}}}}
	got := SuggestFromSnapshot(Name{Kind: "column", Name: "nme"}, &snap, "select nme from users")
	if !reflect.DeepEqual(got, []string{"name", "nmae"}) {
		t.Fatal(got)
	}
	if got := SuggestFromSnapshot(Name{Kind: "table", Name: "user"}, &snap, ""); !reflect.DeepEqual(got, []string{"users"}) {
		t.Fatal(got)
	}
	if got := SuggestFromSnapshot(Name{Kind: "column", Name: "nme"}, nil, ""); len(got) != 0 {
		t.Fatal(got)
	}
}
