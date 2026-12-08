package sqlutil

import (
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"testing"
)

func TestBulkGraphRelationsCompositeFKAndTruncation(t *testing.T) {
	g := AssembleBulkGraph("s", []BulkRel{{ID: "db:s/table:a", Name: "a", Kind: model.NodeTable}, {ID: "db:s/table:b", Name: "b", Kind: model.NodeTable}}, []BulkCol{{Table: "a", Name: "id", DataType: "int"}, {Table: "a", Name: "bid", Nullable: true}, {Table: "b", Name: "id"}}, [][2]string{{"a", "id"}}, []BulkFK{{Table: "a", Name: "fk", Column: "bid", RefTable: "b", RefColumn: "id"}, {Table: "a", Name: "fk", Column: "id", RefTable: "b", RefColumn: "other"}}, 1)
	if !g.Truncated || !g.Relationships || len(g.Tables) != 1 || !g.Tables[0].Columns[0].PrimaryKey || !g.Tables[0].Columns[1].ForeignKey || len(g.Edges) != 1 || len(g.Edges[0].FromColumns) != 2 || g.Edges[0].ToSchema != "s" {
		t.Fatal(g)
	}
}
