package mongodb

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestCurrentMongoNumbersPreserveInt32AndExplicitLong(t *testing.T) {
	for _, tc := range []struct {
		input any
		want  any
	}{
		{json.Number("1"), int32(1)},
		{json.Number("-2147483648"), int32(-2147483648)},
		{json.Number("2147483648"), int64(2147483648)},
		{json.Number("1.0"), float64(1)},
		{map[string]any{"$numberLong": "1"}, int64(1)},
	} {
		got, err := jsonToBSON(tc.input)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("input %#v got %T %#v (%v), want %T %#v", tc.input, got, got, err, tc.want, tc.want)
		}
	}
}

func TestCurrentMongoShowHelpersAreShellExpressions(t *testing.T) {
	for input, want := range map[string]string{
		"  show  collections; ":        "db.getCollectionNames()",
		"show tables":                  "db.getCollectionNames()",
		"show dbs":                     "db.getMongo().getDBNames()",
		"show databases":               "db.getMongo().getDBNames()",
		"show users":                   "",
		"show tables; db.items.find()": "",
	} {
		if got := shellHelper(input); got != want {
			t.Errorf("%q got %q, want %q", input, got, want)
		}
	}
	body := mongoshExpression("db.getCollectionNames()", 50)
	if !strings.Contains(body, "typeof item === 'string' ? item : EJSON.stringify(item") {
		t.Fatal("shell expression still quotes plain string output")
	}
}
