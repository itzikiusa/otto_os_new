package mongodb

import (
	"context"
	"encoding/json"
	"fmt"
	"go.mongodb.org/mongo-driver/v2/bson"
	"os"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
	"strings"
	"testing"
	"time"
)

type sourceASTFixture struct{ cases map[string]json.RawMessage }

func TestSQLNativeFacadeUsesSourceTranslationAndNoShellFallback(t *testing.T) {
	fixture := mongoSQLFixture(t)
	wire := startMongoWire(t, false)
	wire.mu.Lock()
	wire.reply = func(command bson.D) bson.D {
		if command[0].Key == "find" {
			return bson.D{{Key: "ok", Value: 1.0}, {Key: "cursor", Value: bson.D{{Key: "id", Value: int64(0)}, {Key: "ns", Value: "chosen.users"}, {Key: "firstBatch", Value: bson.A{bson.D{{Key: "a", Value: int64(1)}}}}}}}
		}
		return bson.D{{Key: "ok", Value: 1.0}}
	}
	wire.mu.Unlock()
	driver := New(fixture)
	cfg := model.FromConfig(dbconfig.ResolvedConfig{Host: "127.0.0.1", Port: wire.port, Params: map[string]json.RawMessage{}})
	defer driver.Close(context.Background(), cfg.CacheKey())
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	node := "chosen"
	query := "SELECT a, b FROM users WHERE age > 21 AND status = 'active' ORDER BY age DESC LIMIT 10"
	result, err := driver.Run(ctx, cfg, model.QueryRequest{Statement: query, Node: &node, ReadOnly: true})
	if err != nil || len(result.Rows) != 1 || result.Message == nil || !strings.HasPrefix(*result.Message, "Translated from SQL → db.users.find(") {
		t.Fatal(result, err)
	}
	withoutParser := New()
	if _, err := withoutParser.Run(ctx, cfg, model.QueryRequest{Statement: query, Node: &node}); err == nil || !strings.Contains(err.Error(), "source SQL AST adapter") {
		t.Fatal("missing parser must never run a shell or claim success", err)
	}
}

func TestSQLFloatNegationAndMinimalJSONEscaping(t *testing.T) {
	translator := sqlTranslator{}
	expr := map[string]any{"UnaryOp": map[string]any{"op": "Minus", "expr": map[string]any{"Value": map[string]any{"value": map[string]any{"Number": []any{"1.0", false}}}}}}
	value, err := translator.value(expr)
	if err != nil || compactSQL(value) != "-1.0" {
		t.Fatal(value, err)
	}
	if got := compactSQL(object("x", "<&>")); got != `{"x":"<&>"}` {
		t.Fatal(got)
	}
}

func mongoSQLFixture(t *testing.T) *sourceASTFixture {
	t.Helper()
	raw, err := os.ReadFile("../../sqlast/testdata/mongo-source.json")
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct {
		Cases []struct {
			SQL    string          `json:"sql"`
			Result json.RawMessage `json:"result"`
		} `json:"cases"`
	}
	if err = json.Unmarshal(raw, &corpus); err != nil {
		t.Fatal(err)
	}
	fixture := &sourceASTFixture{cases: map[string]json.RawMessage{}}
	for _, c := range corpus.Cases {
		fixture.cases[c.SQL] = c.Result
	}
	if len(fixture.cases) != 9 {
		t.Fatal("source corpus changed", len(fixture.cases))
	}
	return fixture
}
func (f *sourceASTFixture) Parse(_ context.Context, dialect sqlast.Dialect, query string) (*sqlast.Document, error) {
	if dialect != sqlast.Generic {
		return nil, fmt.Errorf("wrong dialect")
	}
	raw, ok := f.cases[query]
	if !ok {
		return nil, fmt.Errorf("SQL fixture absent")
	}
	return sqlast.DecodeDocument(raw)
}
func (*sourceASTFixture) Tokenize(context.Context, sqlast.TokenizeRequest) (*sqlast.Tokens, error) {
	return nil, fmt.Errorf("translator must consume AST")
}
func (*sourceASTFixture) Format(context.Context, sqlast.FormatRequest) (string, error) {
	return "", fmt.Errorf("supported source fixtures must not need unsupported-node formatting")
}
func TestTranslateEveryFrozenSourceMongoSQLGolden(t *testing.T) {
	parser := mongoSQLFixture(t)
	cases := []struct{ sql, want string }{
		{"SELECT a, b FROM users WHERE age > 21 AND status = 'active' ORDER BY age DESC LIMIT 10", `db.users.find({"age":{"$gt":21},"status":"active"}, {"a":1,"b":1}).sort({"age":-1}).limit(10)`},
		{"SELECT * FROM players WHERE country IN ('US','CA') AND name LIKE 'jo%'", `db.players.find({"country":{"$in":["US","CA"]},"name":{"$regex":"^jo.*$","$options":"i"}})`},
		{"SELECT COUNT(*) FROM events WHERE kind = 'bet'", `db.events.countDocuments({"kind":"bet"})`},
		{"SELECT country, COUNT(*) AS n FROM players GROUP BY country ORDER BY n DESC LIMIT 5", `db.players.aggregate([{"$group":{"_id":"$country","n":{"$sum":1}}},{"$sort":{"n":-1}},{"$limit":5}])`},
		{"SELECT COUNT(*) AS total, AVG(amount) AS avg_amt FROM bets WHERE status = 'won'", `db.bets.aggregate([{"$match":{"status":"won"}},{"$group":{"_id":null,"total":{"$sum":1},"avg_amt":{"$avg":"$amount"}}}])`},
		{"SELECT * FROM c WHERE NOT (status = 'x')", `db.c.find({"$nor":[{"status":"x"}]})`},
		{"SELECT p.name, a.amount FROM players p JOIN accounts a ON p.id = a.player_id WHERE a.amount > 100", `db.players.aggregate([{"$lookup":{"from":"accounts","localField":"id","foreignField":"player_id","as":"a"}},{"$unwind":"$a"},{"$match":{"a.amount":{"$gt":100}}},{"$project":{"name":1,"a.amount":1}}])`},
		{"SELECT * FROM orders o LEFT JOIN customers c ON o.cust_id = c.id", `db.orders.aggregate([{"$lookup":{"from":"customers","localField":"cust_id","foreignField":"id","as":"c"}},{"$unwind":{"path":"$c","preserveNullAndEmptyArrays":true}}])`},
	}
	for _, tt := range cases {
		t.Run(tt.sql, func(t *testing.T) {
			got, err := translateSQL(context.Background(), parser, tt.sql)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Fatalf("got  %s\nwant %s", got, tt.want)
			}
		})
	}
	if _, err := translateSQL(context.Background(), parser, "SELECT * FROM a RIGHT JOIN b ON a.id = b.id"); err == nil || err.Error() != "only INNER and LEFT JOIN translate to Mongo ($lookup)" {
		t.Fatal(err)
	}
	if _, err := translateSQL(context.Background(), nil, "SELECT * FROM c"); err == nil {
		t.Fatal("missing parser claimed translation success")
	}
}
