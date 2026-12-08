package dbviewer

import (
	"context"
	"otto/internal/dbdrivers/model"
	"testing"
)

func TestSchemaContextMatchesSourceFullLayout(t *testing.T) {
	s, id, d := graphFixture(t)
	d.bulk = &model.SchemaGraph{Schema: "shop", Tables: []model.GraphTable{{Name: "orders", Columns: []model.GraphColumn{{Name: "id", DataType: "int", PrimaryKey: true}, {Name: "customer_id", DataType: "int", ForeignKey: true}, {Name: "note", DataType: "text", Nullable: true}}}, {Name: "empty"}}, Edges: []model.GraphEdge{{FromTable: "orders", FromColumns: []string{"customer_id"}, ToSchema: "shop", ToTable: "customers", ToColumns: []string{"id"}}}, Relationships: true, Truncated: true}
	got := mustValue(s.SchemaContext(context.Background(), id, "alice", testPtr("db:shop/table:orders")))
	want := "# Database schema: shop\n2 table(s)/collection(s). (list truncated — more tables exist than shown)\n\n## orders\n- id int [PK, NOT NULL]\n- customer_id int [FK, NOT NULL]\n- note text\n\n## empty\n(no columns introspected)\n\n## Foreign keys\n- orders(customer_id) -> shop.customers(id)\n\n"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	summary := mustValue(s.SchemaSummary(context.Background(), id, "alice", testPtr("shop"), 40))
	if summary != "orders(id int, customer_id int, note text)\nempty()\n" {
		t.Fatal(summary)
	}
}
func TestSchemaContextEmptyDefaultAndRedisCanonicalScope(t *testing.T) {
	for _, tc := range []struct {
		node *string
		want string
	}{{nil, ""}, {testPtr("db:shop/table:t"), "shop"}, {testPtr("shop"), "shop"}, {testPtr("kdb:003/key:x"), "3"}} {
		if got := nodeToSchema(tc.node); got != tc.want {
			t.Fatal(got, tc.want)
		}
	}
	s, id, _ := queryFixture(t, false)
	got := mustValue(s.SchemaContext(context.Background(), id, "alice", nil))
	if got != "# Database schema: (default)\n0 table(s)/collection(s). (this engine exposes no foreign-key relationships)\n\n" {
		t.Fatal(got)
	}
	if got := mustValue(s.SchemaSummary(context.Background(), id, "alice", nil, 40)); got != "(no tables introspected)" {
		t.Fatal(got)
	}
}
