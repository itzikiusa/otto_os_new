package mongodb

import (
	"go.mongodb.org/mongo-driver/v2/bson"
	"reflect"
	"strings"
	"testing"
)

func TestCommandParserAndReadOnlyUseSameResolvedOperation(t *testing.T) {
	cases := []struct {
		source, op string
		read       bool
	}{
		{`db.system.profile.find({status:'ok'}, {z:1,a:1}).sort({z:-1,a:1}).limit(5)`, "find", true},
		{`db.c.find({message:'a\"b)'}).count()`, "count", true},
		{`db.c.aggregate([{$match:{note:'$out'}},{$count:'n'}])`, "aggregate", true},
		{`db.c.aggregate([{$match:{}},{$out:'target'}])`, "aggregate", false},
		{`db.c.distinct('name',{active:true})`, "distinct", true},
		{`db.c.countDocuments({})`, "countDocuments", true},
		{`db.c.getIndexes()`, "getIndexes", true},
		{`db.c.replaceOne({_id:1},{title:'after'})`, "replaceOne", false},
		{`db.c.updateMany({},{$set:{value:1}})`, "updateMany", false},
		{`db.c.insertOne({text:'db.c.find({})'})`, "insertOne", false},
		{`db.c.insertMany([{a:1},{a:2}])`, "insertMany", false},
		{`db.c.deleteOne({})`, "deleteOne", false},
		{`db.c.deleteMany({})`, "deleteMany", false},
		{`db.c.createIndex({z:1,a:-1},{unique:true})`, "createIndex", false},
		{`db.c.dropIndex('z_1')`, "dropIndex", false},
		{`{collection:'c', op:'find', filter:{a:1}, limit:0}`, "find", true},
	}
	for _, tt := range cases {
		t.Run(tt.source, func(t *testing.T) {
			p, err := parseCommand(tt.source)
			if err != nil {
				t.Fatal(err)
			}
			if p.Op != tt.op {
				t.Fatal(p.Op)
			}
			if got := statementIsReadOnly(tt.source); got != tt.read {
				t.Fatalf("read %v want %v", got, tt.read)
			}
		})
	}
	parsed, err := parseCommand(cases[0].source)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Collection != "system.profile" || parsed.Limit == nil || *parsed.Limit != 5 || !reflect.DeepEqual(parsed.Sort, bson.D{{Key: "z", Value: int64(-1)}, {Key: "a", Value: int64(1)}}) {
		t.Fatalf("%#v", parsed)
	}
	for _, bad := range []string{`db.c.find({}).insertOne({})`, `db.c.sort({a:1})`, `db.c.find({}).limit(-1)`, `db.c.distinct('a').limit(1)`, `db.c.find({},{},{})`, `db.c.deleteOne()`, `{collection:'c',op:'deleteMany'}`, `{collection:'c',op:'find',collation:{}}`, `db.c.find({}) /* unclosed`, `db.c.find({}).explain().limit(1)`} {
		t.Run("reject_"+bad, func(t *testing.T) {
			if _, err := parseCommand(bad); err == nil {
				t.Fatal("accepted invalid command")
			}
			if statementIsReadOnly(bad) {
				t.Fatal("unparseable command classified read-only")
			}
		})
	}
}
func TestSplitStatementsPreservesSourceQuotingAndComments(t *testing.T) {
	input := "/* lead */ db.c.find({query: `SELECT ';' FROM x`, note:'a;b'}); // comment\n db.c.insertOne({x:[1,2]}); /* only */"
	got := splitStatements(input)
	if len(got) != 2 || !strings.HasPrefix(got[0], "db.c.find(") || got[1] != "db.c.insertOne({x:[1,2]})" {
		t.Fatal(got)
	}
}
func TestConstructorNullIsNotAbsent(t *testing.T) {
	for _, src := range []string{"ISODate(null)", "new Date(null)", "ObjectId(null)"} {
		if _, err := parseValue(src); err == nil {
			t.Fatal("null silently treated as missing", src)
		}
	}
}
