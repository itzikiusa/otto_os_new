package mongodb

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func jsonText(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var canonical any
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.UseNumber()
	if err := decoder.Decode(&canonical); err != nil {
		t.Fatal(err)
	}
	data, err = json.Marshal(canonical)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
func TestMongoLiteralSourceSuperset(t *testing.T) {
	cases := []struct{ input, want string }{
		{`{ a: 1, b: 'two', c: [true, null,], }`, `{"a":1,"b":"two","c":[true,null]}`},
		{"{ // comment\n a: 0x10, /* block */ b: `SELECT ('x')` }", `{"a":16,"b":"SELECT ('x')"}`},
		{`{id:ObjectId('507f1f77bcf86cd799439011'),n:NumberLong('9007199254740993'),d:ISODate('2024-01-02'),r:/a\/b/ig}`, `{"d":{"$date":"2024-01-02"},"id":{"$oid":"507f1f77bcf86cd799439011"},"n":{"$numberLong":"9007199254740993"},"r":{"$regularExpression":{"options":"ig","pattern":"a\\/b"}}}`},
		{`{a:'a\éb', b:'\日本語'}`, `{"a":"aéb","b":"日本語"}`},
	}
	for _, tt := range cases {
		t.Run(tt.input, func(t *testing.T) {
			value, err := parseValue(tt.input)
			if err != nil {
				t.Fatal(err)
			}
			if got := jsonText(t, value); got != tt.want {
				t.Fatalf("got %s want %s", got, tt.want)
			}
		})
	}
	for _, input := range []string{"undefined", "NaN", "Infinity", "Date()", "someVar", "1+2", "`${value}`", `'\ud800'`, "{a:1}/*", "NumberLong(1,2)"} {
		t.Run("reject_"+input, func(t *testing.T) {
			if _, err := parseValue(input); err == nil {
				t.Fatal("unsupported expression accepted")
			}
		})
	}
	if _, err := parseValue(strings.Repeat("[", 128) + strings.Repeat("]", 128)); err != nil {
		t.Fatal(err)
	}
	if _, err := parseValue(strings.Repeat("[", 129) + strings.Repeat("]", 129)); err == nil {
		t.Fatal("depth bound missing")
	}
	ordered, err := parseValue(`{z:1,a:2,z:3}`)
	if err != nil {
		t.Fatal(err)
	}
	document, err := jsonToBSON(ordered)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(document, bson.D{{Key: "z", Value: int32(3)}, {Key: "a", Value: int32(2)}}) {
		t.Fatalf("document field order lost: %#v", document)
	}
}

func TestEJSONTypedRoundTripPreservesNumbersTypesAndOperators(t *testing.T) {
	inputs := []any{
		map[string]any{"$numberLong": "9007199254740993"}, map[string]any{"$numberLong": "-9223372036854775808"},
		map[string]any{"$oid": "507f1f77bcf86cd799439011"}, map[string]any{"$date": "2024-01-02"},
		map[string]any{"$numberDecimal": "1.2300"}, map[string]any{"$uuid": "00112233-4455-6677-8899-aabbccddeeff"},
		map[string]any{"$binary": map[string]any{"base64": "AQID", "subType": "80"}},
		map[string]any{"$timestamp": map[string]any{"t": json.Number("4294967295"), "i": json.Number("2")}},
		map[string]any{"$regularExpression": map[string]any{"pattern": "^a", "options": "i"}},
		map[string]any{"$set": map[string]any{"n": json.Number("7")}},
	}
	for _, input := range inputs {
		t.Run(jsonText(t, input), func(t *testing.T) {
			value, err := jsonToBSON(input)
			if err != nil {
				t.Fatal(err)
			}
			again, err := jsonToBSON(bsonToJSONTyped(value))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(value, again) {
				t.Fatalf("roundtrip %#v -> %#v", value, again)
			}
		})
	}
	if got := jsonText(t, bsonToJSONTyped(int64(1<<53))); got != "9007199254740992" {
		t.Fatal(got)
	}
	if got := jsonText(t, bsonToJSONTyped(int64((1<<53)+1))); got != `{"$numberLong":"9007199254740993"}` {
		t.Fatal(got)
	}
	if got := jsonText(t, bsonToJSONTyped(math.Inf(1))); got != `{"$numberDouble":"Infinity"}` {
		t.Fatal(got)
	}
	for _, bad := range []any{map[string]any{"$numberInt": "2147483648"}, map[string]any{"$date": 1.5}, map[string]any{"$timestamp": map[string]any{"t": -1, "i": 0}}, map[string]any{"$binary": map[string]any{"base64": "!"}}} {
		if _, err := jsonToBSON(bad); err == nil {
			t.Fatalf("accepted invalid %#v", bad)
		}
	}
}

func TestKeysetSpansBSONTypeBracketsAndEligibility(t *testing.T) {
	base := bson.D{{Key: "$or", Value: bson.A{bson.D{{Key: "x", Value: int64(1)}}, bson.D{{Key: "y", Value: int64(2)}}}}}
	filter, sort, eligible, err := keysetFilter(base, nil, false, "last-string")
	if err != nil || !eligible {
		t.Fatalf("%v %v", eligible, err)
	}
	if !reflect.DeepEqual(sort, bson.D{{Key: "_id", Value: int32(1)}}) {
		t.Fatalf("sort %#v", sort)
	}
	and := filter[0].Value.(bson.A)
	if !reflect.DeepEqual(and[0], base) {
		t.Fatal("logical filter overwritten")
	}
	after := and[1].(bson.D)
	if after[0].Key != "$or" {
		t.Fatal(after)
	}
	types := after[0].Value.(bson.A)[1].(bson.D)[0].Value.(bson.D)[0].Value.(bson.A)
	if !reflect.DeepEqual(types, bson.A{"object", "binData", "objectId", "bool", "date", "timestamp", "regex", "maxKey"}) {
		t.Fatal(types)
	}
	for _, tt := range []struct {
		filter, sort bson.D
		limit        bool
	}{{nil, nil, true}, {bson.D{{Key: "_id", Value: 1}}, nil, false}, {nil, bson.D{{Key: "_id", Value: -1}}, false}, {nil, bson.D{{Key: "a", Value: 1}}, false}} {
		_, _, ok, err := keysetFilter(tt.filter, tt.sort, tt.limit, nil)
		if err != nil || ok {
			t.Fatalf("ineligible accepted: %#v", tt)
		}
	}
	if _, _, _, err := keysetFilter(nil, nil, false, map[string]any{"$oid": "bad"}); err == nil || !strings.Contains(err.Error(), "invalid keyset cursor:") {
		t.Fatal(err)
	}
}

func TestEJSONUUIDUsesSourceUUIDParserForms(t *testing.T) {
	for _, text := range []string{"00112233445566778899aabbccddeeff", "{00112233-4455-6677-8899-aabbccddeeff}", "urn:uuid:00112233-4455-6677-8899-aabbccddeeff"} {
		value, err := jsonToBSON(map[string]any{"$uuid": text})
		if err != nil {
			t.Fatal(text, err)
		}
		if got := jsonText(t, bsonToJSONTyped(value)); got != `{"$uuid":"00112233-4455-6677-8899-aabbccddeeff"}` {
			t.Fatal(got)
		}
	}
}
