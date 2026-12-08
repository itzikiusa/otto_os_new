package brokers

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"otto/internal/orderedjson"
	"reflect"
	"strings"
	"testing"
)

type avroOracleRow struct {
	ID, Op, Schema, BodyHex, ValueDebug, Compact, Pretty, DecodeError, SchemaError, WriterError string
	Converted                                                                                   json.RawMessage
	SchemaOK                                                                                    bool
	BytesConsumed                                                                               uint64
	SourceAssertionsPassed                                                                      int
}

func avroOracle(t *testing.T) []avroOracleRow {
	return avroOracleFile(t, "testdata/avro-oracle-source.jsonl", 229)
}
func avroOracleFile(t *testing.T, path string, count int) []avroOracleRow {
	t.Helper()
	f, e := os.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 4096), 1024*1024)
	var rows []avroOracleRow
	for scanner.Scan() {
		var row struct {
			ID                     string          `json:"id"`
			Op                     string          `json:"op"`
			Schema                 string          `json:"schema"`
			BodyHex                string          `json:"body_hex"`
			ValueDebug             string          `json:"value_debug"`
			Compact                string          `json:"compact"`
			Pretty                 string          `json:"pretty"`
			DecodeError            string          `json:"decode_error"`
			SchemaError            string          `json:"schema_error"`
			WriterError            string          `json:"writer_error"`
			Converted              json.RawMessage `json:"converted"`
			SchemaOK               bool            `json:"schema_ok"`
			BytesConsumed          uint64          `json:"bytes_consumed"`
			SourceAssertionsPassed int             `json:"source_assertions_passed"`
		}
		if e = json.Unmarshal(scanner.Bytes(), &row); e != nil {
			t.Fatal(e)
		}
		rows = append(rows, avroOracleRow{row.ID, row.Op, row.Schema, row.BodyHex, row.ValueDebug, row.Compact, row.Pretty, row.DecodeError, row.SchemaError, row.WriterError, row.Converted, row.SchemaOK, row.BytesConsumed, row.SourceAssertionsPassed})
	}
	if e = scanner.Err(); e != nil {
		t.Fatal(e)
	}
	if len(rows) != count {
		t.Fatal("missing source rows", len(rows))
	}
	return rows
}
func comparableJSON(t *testing.T, b []byte) any {
	t.Helper()
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v any
	if e := d.Decode(&v); e != nil {
		t.Fatal(e, string(b))
	}
	return v
}
func TestSourceAvroDatumDifferential(t *testing.T) {
	n := 0
	for _, row := range avroOracle(t) {
		if row.Op != "datum" && row.Op != "roundtrip" && row.Op != "source_record" {
			continue
		}
		if row.WriterError != "" {
			continue
		}
		n++
		t.Run(row.ID, func(t *testing.T) {
			body, e := hex.DecodeString(row.BodyHex)
			if e != nil {
				t.Fatal(e)
			}
			v, consumed, e := decodeAvroDatum(row.Schema, body)
			if row.DecodeError != "" {
				if consumed != row.BytesConsumed {
					t.Fatal("error consumed", consumed, row.BytesConsumed)
				}
				if e == nil || e.Error() != row.DecodeError {
					t.Fatalf("got%v want%s", e, row.DecodeError)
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
			if !reflect.DeepEqual(comparableJSON(t, raw), comparableJSON(t, row.Converted)) {
				t.Fatalf("got%s want%s", raw, row.Converted)
			}
			// Apache Map uses a randomized HashMap; all other Value trees have
			// deterministic ordering and must retain exact source serialization.
			if !strings.Contains(row.ValueDebug, "Map(") {
				if string(raw) != row.Compact {
					t.Fatal("compact", string(raw), row.Compact)
				}
				text, err := pretty(v)
				if err != nil || text != row.Pretty {
					t.Fatal("pretty", text, row.Pretty, err)
				}
			}
			if consumed != row.BytesConsumed {
				t.Fatal("consumed", consumed, row.BytesConsumed)
			}
		})
	}
	if n != 115 {
		t.Fatal("missing datum controls", n)
	}
}
func TestSourceAvroOriginalRecordAssertions(t *testing.T) {
	for _, row := range avroOracle(t) {
		if row.ID != "source-avro-record-decodes" {
			continue
		}
		body, e := hex.DecodeString(row.BodyHex)
		if e != nil {
			t.Fatal(e)
		}
		v, e := AvroToJSON(row.Schema, body)
		if e != nil {
			t.Fatal(e)
		}
		o, ok := v.(*orderedjson.Object)
		if !ok {
			t.Fatal(v)
		}
		id, _ := o.Get("id")
		name, _ := o.Get("name")
		if id != int64(42) {
			t.Fatal(id)
		}
		if name != "neo" {
			t.Fatal(name)
		}
		if row.SourceAssertionsPassed != 2 {
			t.Fatal("original Rust controls missing")
		}
		return
	}
	t.Fatal("source record case missing")
}
func TestSourceAvroSchemaDifferential(t *testing.T) {
	n := 0
	for _, row := range avroOracle(t) {
		if row.Op != "schema" {
			continue
		}
		n++
		_, e := ParseAvroSchema(row.Schema)
		if row.SchemaError != "" {
			if e == nil || e.Error() != row.SchemaError {
				t.Fatal(row.ID, e, row.SchemaError)
			}
		} else if e != nil || !row.SchemaOK {
			t.Fatal(row.ID, e)
		}
	}
	if n != 6 {
		t.Fatal(n)
	}
}
