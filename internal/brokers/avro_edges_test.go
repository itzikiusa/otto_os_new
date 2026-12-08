package brokers

import (
	"encoding/hex"
	"otto/internal/orderedjson"
	"reflect"
	"testing"
)

// Derived from upstream decode.rs UUID String/Bytes/Fixed branches and
// Details::MapKeyType/ReadDuration. Supplemental root capture is staged too.
func TestAvroSourceAdditionalLogicalRepresentations(t *testing.T) {
	b, _ := hex.DecodeString("12345678abcd4abc8def1234567890ab")
	for _, tc := range []struct {
		name, schema string
		body         []byte
		want         any
		failure      string
	}{
		{"uuid-bytes", `{"type":"bytes","logicalType":"uuid"}`, append(avroTestLong(16), b...), "12345678-abcd-4abc-8def-1234567890ab", ""},
		{"uuid-fixed", `{"type":"fixed","name":"U","size":16,"logicalType":"uuid"}`, b, "12345678-abcd-4abc-8def-1234567890ab", ""},
		{"uuid-short-fixed", `{"type":"fixed","name":"U","size":3,"logicalType":"uuid"}`, []byte{0, 0, 0}, "AAAA", ""},
		{"uuid-short-bytes", `{"type":"bytes","logicalType":"uuid"}`, []byte{2, 0}, nil, "Failed to convert Fixed bytes to UUID: invalid length: expected 16 bytes, found 1"},
		{"map-null-key", `{"type":"map","values":"null"}`, []byte{2, 6, 'a'}, nil, "Map key is not a string; key type is Null"},
		{"duration-truncated", `{"type":"fixed","name":"D","size":12,"logicalType":"duration"}`, []byte{0}, nil, "Failed to read duration: failed to fill whole buffer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v, e := AvroToJSON(tc.schema, tc.body)
			if tc.failure != "" {
				if e == nil || e.Error() != tc.failure {
					t.Fatalf("got %v want %s", e, tc.failure)
				}
				return
			}
			if e != nil || v != tc.want {
				t.Fatalf("got %v/%v want %v", v, e, tc.want)
			}
		})
	}
}

func TestAvroExtraSourceDifferential(t *testing.T) {
	for _, r := range avroOracleFile(t, "testdata/avro-extra-source.jsonl", 34) {
		t.Run(r.ID, func(t *testing.T) {
			schema, e := ParseAvroSchema(r.Schema)
			if r.Op == "schema" {
				if r.SchemaError != "" {
					if e == nil || e.Error() != r.SchemaError {
						t.Fatalf("got %v want %s", e, r.SchemaError)
					}
				} else if e != nil || !r.SchemaOK {
					t.Fatal(e, r.SchemaOK)
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			b, e := hex.DecodeString(r.BodyHex)
			if e != nil {
				t.Fatal(e)
			}
			v, used, e := schema.decode(b)
			if used != r.BytesConsumed {
				t.Fatal("consumed", used, r.BytesConsumed)
			}
			if r.DecodeError != "" {
				if e == nil || e.Error() != r.DecodeError {
					t.Fatalf("got %v want %s", e, r.DecodeError)
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			raw, e := orderedjson.Marshal(v)
			if e != nil {
				t.Fatal(e)
			}
			if !reflect.DeepEqual(comparableJSON(t, raw), comparableJSON(t, r.Converted)) {
				t.Fatal(string(raw), string(r.Converted))
			}
			if string(raw) != r.Compact {
				t.Fatal("compact", string(raw), r.Compact)
			}
			text, e := pretty(v)
			if e != nil || text != r.Pretty {
				t.Fatal(text, r.Pretty, e)
			}
		})
	}
}
