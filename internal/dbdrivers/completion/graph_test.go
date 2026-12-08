package completion

import (
	"otto/internal/dbdrivers/model"
	"testing"
)

func TestSnapshotFromScopedGraphOnlyPreservesAuthorizedNames(t *testing.T) {
	g := model.SchemaGraph{Schema: "allowed", Tables: []model.GraphTable{{Name: "t", Kind: model.NodeView, Columns: []model.GraphColumn{{Name: "plain", DataType: "text"}, {Name: "id", PrimaryKey: true}}}}}
	s := SnapshotFromGraph(g)
	if len(s.Databases) != 1 || s.Databases[0] != "allowed" || s.Objects[0].Kind != model.ObjView || s.Objects[0].Fields[0].Name != "id" || s.Objects[0].Fields[0].Rank != model.RankPK {
		t.Fatal(s)
	}
}
