package completion

import (
	"fmt"
	"otto/internal/dbdrivers/model"
	"testing"
)

func TestSQLContextSuffixAliasesAndRoutine(t *testing.T) {
	for _, c := range []struct {
		prefix, suffix   string
		want             SQLExpect
		table, qualifier string
	}{{"SELECT u.", " FROM users u", ExpectColumn, "users", "u"}, {"SELECT 'FROM fake'; SELECT * FROM ", "", ExpectTable, "", ""}, {"CALL ", "", ExpectRoutine, "", ""}, {"SELECT * FROM db.orders AS o JOIN users u ON o.", "", ExpectColumn, "orders", "o"}, {"INSERT INTO t (", "", ExpectColumn, "t", ""}} {
		got := AnalyzeSQL(c.prefix, c.suffix)
		if got.Expect != c.want {
			t.Fatal(c, got)
		}
		if c.table != "" && (len(got.Tables) == 0 || got.Tables[0].Name != c.table) {
			t.Fatal(c, got)
		}
		if got.Qualifier != c.qualifier {
			t.Fatal(c, got)
		}
	}
}
func TestAssembleDefaultResolvesScopeRanksAndFallback(t *testing.T) {
	snap := &model.SchemaSnapshot{Objects: []model.ObjectSnap{{Name: "users", Fields: []model.FieldSnap{{Name: "id", Rank: model.RankPK}, {Name: "name", Rank: model.RankPlain}}}, {Name: "other", Fields: []model.FieldSnap{{Name: "secret", Rank: model.RankPlain}}}}}
	items := AssembleDefault(snap, model.CompletionContext{Prefix: "SELECT u.", Suffix: " FROM users u"})
	if len(items) != 2 || items[0].Label != "id" || *items[0].Score != 95 || *items[1].Score != 55 {
		t.Fatal(items)
	}
	items = AssembleDefault(snap, model.CompletionContext{Prefix: "WHERE missing."})
	if len(items) != 3 || *items[0].Score != 10 {
		t.Fatal(items)
	}
}
func TestFinalizeFuzzyFilteringCapAndStableUncappedOrder(t *testing.T) {
	if TypedWord("db.Üser_1") != "üser_1" || !FuzzyContains("UserAccount", "uac") {
		t.Fatal("word matching")
	}
	a := int32(1)
	b := int32(100)
	r := model.CompletionResponse{Items: []model.CompletionItem{{Label: "beta", Score: &a}, {Label: "alpha", Score: &b}}}
	Finalize(&r, "")
	if r.Items[0].Label != "beta" {
		t.Fatal("uncapped resort")
	}
	r.Items = nil
	for i := 0; i < 1600; i++ {
		r.Items = append(r.Items, model.CompletionItem{Label: fmt.Sprintf("field_%d", i), Score: &a})
	}
	Finalize(&r, "fi")
	if len(r.Items) != 1500 || !r.Truncated {
		t.Fatal(len(r.Items), r.Truncated)
	}
}
func TestMongoContextAndDottedFields(t *testing.T) {
	for _, c := range []struct {
		prefix string
		want   MongoExpect
	}{{"db.", MongoCollection}, {"db.users.fi", MongoMethod}, {"db.users.find({ ", MongoField}, {"db.users.find({ x: ", MongoAny}} {
		ctx := AnalyzeMongo(c.prefix)
		if ctx.Expect != c.want {
			t.Fatal(c, ctx)
		}
	}
	ctx := AnalyzeMongo("db.users.find({ ")
	items := AssembleMongo(ctx, []string{"users"}, []model.FieldSnap{{Name: "address.city", Rank: model.RankIndex}}, nil, nil)
	if len(items) != 1 || items[0].InsertText == nil || *items[0].InsertText != "\"address.city\"" || *items[0].Score != 95 {
		t.Fatal(items)
	}
}
