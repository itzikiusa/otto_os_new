package mongodb

import (
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/completion"
	"testing"
)

func TestHostSQLRecognitionMatchesExecutor(t *testing.T) {
	for _, statement := range []string{"SELECT * FROM c", " -- comment\nSELECT * FROM c", "db.c.find({})", "selection", " /* x */ SELECT * FROM c"} {
		if got := LooksLikeSQL(statement); got != looksLikeSQL(statement) {
			t.Fatal(statement, got)
		}
	}
}

func TestHostSQLCollectionUsesSourceAliasThenFirstTableThenNode(t *testing.T) {
	node := "selected"
	cases := []struct{ sql, want string }{{"SELECT b.na FROM first a JOIN second b ON a.id=b.id", "second"}, {"SELECT na FROM first", "first"}, {"SELECT na", "selected"}}
	for _, tt := range cases {
		ctx := completion.AnalyzeSQL(tt.sql, "")
		got := ResolveSQLCollection(ctx, &node)
		if got == nil || *got != tt.want {
			t.Fatal(tt.sql, got)
		}
	}
	if ResolveSQLCollection(completion.SQLContext{}, nil) != nil {
		t.Fatal("absent fallback")
	}
}
