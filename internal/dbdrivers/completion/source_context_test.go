package completion

import "testing"

func TestSourceSQLContextExpectations(t *testing.T) {
	for _, c := range []struct {
		sql, suffix string
		expect      SQLExpect
		functions   bool
		qualifier   string
	}{
		{"SHOW CREATE PROCEDURE ", "", ExpectRoutine, false, ""}, {"show create function ", "", ExpectRoutine, true, ""}, {"CALL ", "", ExpectRoutine, false, ""}, {"DROP FUNCTION ", "", ExpectRoutine, true, ""}, {"CALL do_thing(", "", ExpectAny, false, ""},
		{"select * from ", "", ExpectTable, false, ""}, {"SELECT * FROM ord", "", ExpectTable, false, ""}, {"select * from orders where ", "", ExpectColumn, false, ""}, {"select * from orders where id = 1 and ", "", ExpectColumn, false, ""}, {"select * from orders o where o.", "", ExpectColumn, false, "o"},
		{"select ", " from orders", ExpectColumn, false, ""}, {"select * from (select * from orders) sub where ", "", ExpectColumn, false, ""}, {"insert into orders (", "", ExpectColumn, false, ""}, {"select * from orders where note = 'taken from stock' and ", "", ExpectColumn, false, ""},
	} {
		t.Run(c.sql, func(t *testing.T) {
			v := AnalyzeSQL(c.sql, c.suffix)
			if v.Expect != c.expect || v.Functions != c.functions || v.Qualifier != c.qualifier {
				t.Fatal(v)
			}
		})
	}
}
func TestSourceSQLContextTableAssertions(t *testing.T) {
	for _, sql := range []string{"select * from orders where ", "select * from shopdb.orders o where ", "select * from `orders` o where ", "select * from customers; select * from orders where ", "select * from orders where note = 'taken from stock' and "} {
		c := AnalyzeSQL(sql, "")
		if len(c.Tables) != 1 || c.Tables[0].Name != "orders" {
			t.Fatal(sql, c)
		}
	}
	c := AnalyzeSQL("select ", " from orders")
	if len(c.Tables) != 1 || c.Tables[0].Name != "orders" || c.Tables[0].Alias != nil {
		t.Fatal(c)
	}
	for _, sql := range []string{"select * from orders o where o.", "select * from shopdb.orders o where "} {
		c := AnalyzeSQL(sql, "")
		if c.Tables[0].Alias == nil || *c.Tables[0].Alias != "o" {
			t.Fatal(c)
		}
	}
	for _, sql := range []string{"select * from orders o join customers c on o.id = c.id where ", "select * from orders o, customers c where "} {
		c := AnalyzeSQL(sql, "")
		names := map[string]bool{}
		for _, v := range c.Tables {
			names[v.Name] = true
		}
		if !names["orders"] || !names["customers"] {
			t.Fatal(c)
		}
	}
}
func TestSourceCurrentStatementAssertions(t *testing.T) {
	for _, c := range [][2]string{{"db.x.find({}); SELECT * FROM c WHERE ", " SELECT * FROM c WHERE "}, {"SELECT * FROM c", "SELECT * FROM c"}, {"SELECT * FROM c WHERE x = 'a;b' AND ", "SELECT * FROM c WHERE x = 'a;b' AND "}} {
		if v := CurrentStatement(c[0]); v != c[1] {
			t.Fatal(v)
		}
	}
}
func TestSourceMongoContextAssertions(t *testing.T) {
	for _, c := range []struct {
		sql              string
		expect           MongoExpect
		collection, path string
	}{
		{"db.", MongoCollection, "", ""}, {"db.cust", MongoCollection, "", ""}, {"db.customers.", MongoMethod, "customers", ""}, {"db.customers.fin", MongoMethod, "customers", ""},
		{"db.customers.find({ ", MongoField, "customers", ""}, {"db.customers.find({ name: ", MongoAny, "customers", ""}, {"db.customers.find({ name: 'x', ", MongoField, "customers", ""}, {"db.orders.find({ $and: [ { ", MongoField, "orders", ""},
		{"db.orders.aggregate([{ $match: { ", MongoField, "orders", ""}, {"db.orders.find({ addr.", MongoField, "orders", "addr."}, {"db.orders.find({ note: '{ not a brace', ", MongoField, "orders", ""},
	} {
		v := AnalyzeMongo(c.sql)
		collection := ""
		if v.Collection != nil {
			collection = *v.Collection
		}
		if v.Expect != c.expect || collection != c.collection || v.PathPrefix != c.path {
			t.Fatal(c, v)
		}
	}
}
