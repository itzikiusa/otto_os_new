package mongodb

import (
	"github.com/itzikiusa/otto-plugin-connectors/internal/orderedjson"
	"go.mongodb.org/mongo-driver/v2/bson"
	"reflect"
	"testing"
)

func TestImportSharedOrderedValuePreservesNestedBSONAndEJSON(t *testing.T) {
	v, e := orderedjson.Decode([]byte(`{"z":{"b":2,"a":1},"amount":{"$numberDecimal":"1.230000"},"rows":[{"n":1}]}`))
	if e != nil {
		t.Fatal(e)
	}
	got, e := jsonToBSON(v)
	if e != nil {
		t.Fatal(e)
	}
	amount, e := bson.ParseDecimal128("1.230000")
	if e != nil {
		t.Fatal(e)
	}
	want := bson.D{{Key: "z", Value: bson.D{{Key: "b", Value: int32(2)}, {Key: "a", Value: int32(1)}}}, {Key: "amount", Value: amount}, {Key: "rows", Value: bson.A{bson.D{{Key: "n", Value: int32(1)}}}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("nested import conversion %v want %v", got, want)
	}
}
