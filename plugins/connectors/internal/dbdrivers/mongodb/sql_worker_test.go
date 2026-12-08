package mongodb

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
)

func actualSQLParser(t *testing.T) sqlast.Parser {
	t.Helper()
	path := os.Getenv("OTTO_SQLAST_WORKER")
	if path == "" {
		var err error
		path, err = filepath.Abs("../../../.cache/rust/sql-ast/debug/otto-sql-ast")
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("required private SQL AST worker unavailable: %v", err)
	}
	client, err := sqlast.NewClient(sqlast.ClientOptions{Executable: path, RequestTimeout: 5 * time.Second, IdleTimeout: time.Second, QueueCapacity: 8})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Error(err)
		}
	})
	return client
}
func TestActualSQLWorkerExtendedMongoTranslation(t *testing.T) {
	if testing.Short() {
		t.Skip("requires the private SQL AST subprocess")
	}
	parser := actualSQLParser(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	positives := []struct{ sql, want string }{
		{"SELECT c.x AS renamed FROM c WHERE x BETWEEN 1 AND 2", `db.c.find({"x":{"$gte":1,"$lte":2}}, {"renamed":"$x"})`},
		{"SELECT * FROM c WHERE x NOT BETWEEN 1 AND 2", `db.c.find({"$or":[{"x":{"$lt":1}},{"x":{"$gt":2}}]})`},
		{"SELECT * FROM c WHERE x NOT IN (1, 2)", `db.c.find({"x":{"$nin":[1,2]}})`},
		{"SELECT * FROM c WHERE x IS NULL AND y IS NOT NULL", `db.c.find({"x":null,"y":{"$ne":null}})`},
		{"SELECT * FROM c WHERE x > 1 AND x < 5", `db.c.find({"$and":[{"x":{"$gt":1}},{"x":{"$lt":5}}]})`},
		{"SELECT * FROM c WHERE x = -1e0 AND y = '<&>'", `db.c.find({"x":-1.0,"y":"<&>"})`},
		{"SELECT a, b, SUM(n) AS total, MIN(n), MAX(n) FROM c GROUP BY a, b", `db.c.aggregate([{"$group":{"_id":{"a":"$a","b":"$b"},"total":{"$sum":"$n"},"min_n":{"$min":"$n"},"max_n":{"$max":"$n"}}}])`},
		{"SELECT COUNT(x) FROM c", `db.c.aggregate([{"$group":{"_id":null,"count":{"$sum":{"$cond":[{"$ne":[{"$ifNull":["$x",null]},null]},1,0]}}}}])`},
		{"SELECT * FROM c WHERE x NOT LIKE 'a_%.+'", `db.c.find({"x":{"$not":{"$regex":"^a..*\\.\\+$","$options":"i"}}})`},
		// The source GenericDialect does not enable supports_order_by_all:
		// ALL is an identifier here, despite a defensive All-AST rejection.
		{"SELECT * FROM c ORDER BY ALL", `db.c.find({}).sort({"ALL":1})`},
	}
	for _, tt := range positives {
		t.Run(tt.sql, func(t *testing.T) {
			got, err := translateSQL(ctx, parser, tt.sql)
			if err != nil || got != tt.want {
				t.Fatalf("got %s %v\nwant %s", got, err, tt.want)
			}
		})
	}
	negatives := []struct{ sql, want string }{
		{"SELECT DISTINCT x FROM c", "DISTINCT is not supported; use Mongo distinct or aggregate"},
		{"SELECT x FROM c HAVING x > 1", "HAVING is not supported"},
		{"SELECT * FROM c UNION SELECT * FROM d", "UNION/set queries are not supported"},
		{"SELECT x FROM c GROUP BY ALL", "GROUP BY ALL is not supported"},
		{"SELECT * FROM c LIMIT 0", "SQL LIMIT must be a positive integer; LIMIT 0 is not supported"},
		{"SELECT * FROM c LIMIT 1 OFFSET 2", "OFFSET, LIMIT BY and LIMIT ALL are not supported"},
		{"SELECT * FROM c WHERE x + 1", "unsupported operator: Plus"},
		{"SELECT COUNT(DISTINCT x) FROM c", "aggregate modifiers require native Mongo aggregation"},
	}
	for _, tt := range negatives {
		t.Run(tt.sql, func(t *testing.T) {
			_, err := translateSQL(ctx, parser, tt.sql)
			if err == nil || err.Error() != tt.want {
				t.Fatalf("got %v want %s", err, tt.want)
			}
		})
	}
	if _, err := translateSQL(ctx, parser, "SELECT"); err == nil || !strings.HasPrefix(err.Error(), "SQL parse error: sql parser error:") {
		t.Fatal(err)
	}
}
