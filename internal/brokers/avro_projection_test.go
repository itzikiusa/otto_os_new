package brokers

import (
	"bufio"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"os"
	"otto/internal/orderedjson"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func avroFixtureInt(t *testing.T, v any) int64 {
	t.Helper()
	n, ok := v.(json.Number)
	if !ok {
		t.Fatal(v)
	}
	x, e := n.Int64()
	if e != nil {
		t.Fatal(e)
	}
	return x
}
func avroFixtureUint(t *testing.T, v any) uint64 {
	t.Helper()
	n, ok := v.(json.Number)
	if !ok {
		t.Fatal(v)
	}
	x, e := strconv.ParseUint(string(n), 10, 64)
	if e != nil {
		t.Fatal(e)
	}
	return x
}
func avroFixture(t *testing.T, value any) any {
	t.Helper()
	o := value.(map[string]any)
	kind := o["kind"].(string)
	v := o["value"]
	switch kind {
	case "null":
		return nil
	case "boolean", "string", "enum", "uuid":
		return v
	case "int", "date", "time_millis":
		return int32(avroFixtureInt(t, v))
	case "long", "time_micros", "timestamp_millis", "timestamp_micros", "local_timestamp_millis", "local_timestamp_micros":
		return avroFixtureInt(t, v)
	case "timestamp_nanos", "local_timestamp_nanos":
		return avroNanosValue{Value: avroFixtureInt(t, v), Local: kind == "local_timestamp_nanos"}
	case "float_bits":
		return math.Float32frombits(uint32(avroFixtureUint(t, v)))
	case "double_bits":
		return math.Float64frombits(avroFixtureUint(t, v))
	case "bytes", "fixed", "decimal":
		b, e := hex.DecodeString(v.(string))
		if e != nil {
			t.Fatal(e)
		}
		if kind == "decimal" {
			return avroDecimalValue(b)
		}
		return b
	case "big_decimal":
		s := v.(string)
		parts := strings.SplitN(strings.ToLower(s), "e", 2)
		exp := int64(0)
		if len(parts) == 2 {
			var e error
			exp, e = strconv.ParseInt(parts[1], 10, 64)
			if e != nil {
				t.Fatal(e)
			}
		}
		digits := parts[0]
		scale := int64(0)
		if i := strings.IndexByte(digits, '.'); i >= 0 {
			scale = int64(len(digits) - i - 1)
			digits = digits[:i] + digits[i+1:]
		}
		coefficient, ok := new(big.Int).SetString(digits, 10)
		if !ok {
			t.Fatal(s)
		}
		return avroBigDecimalValue{Coefficient: coefficient, Scale: scale - exp}
	case "duration":
		return avroDurationValue{uint32(avroFixtureUint(t, o["months"])), uint32(avroFixtureUint(t, o["days"])), uint32(avroFixtureUint(t, o["millis"]))}
	case "union":
		return avroFixture(t, v)
	case "array":
		in := v.([]any)
		a := make([]any, len(in))
		for i, x := range in {
			a[i] = avroFixture(t, x)
		}
		return a
	case "record", "map":
		out := orderedjson.New()
		for _, field := range v.([]any) {
			pair := field.([]any)
			out.Set(pair[0].(string), avroFixture(t, pair[1]))
		}
		return out
	}
	t.Fatal("fixture kind", kind)
	return nil
}
func TestSourceAvroDirectProjectionDifferential(t *testing.T) {
	source := map[string]avroOracleRow{}
	for _, r := range avroOracle(t) {
		source[r.ID] = r
	}
	f, e := os.Open("testdata/avro-oracle-requests.jsonl")
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	n := 0
	for scanner.Scan() {
		var req struct {
			ID, Op string
			Value  any
		}
		decoder := json.NewDecoder(strings.NewReader(scanner.Text()))
		decoder.UseNumber()
		if e = decoder.Decode(&req); e != nil {
			t.Fatal(e)
		}
		if req.Op != "direct" {
			continue
		}
		n++
		row := source[req.ID]
		t.Run(req.ID, func(t *testing.T) {
			actual := projectAvroValue(avroFixture(t, req.Value))
			raw, e := orderedjson.Marshal(actual)
			if e != nil {
				t.Fatal(e)
			}
			if !reflect.DeepEqual(comparableJSON(t, raw), comparableJSON(t, row.Converted)) {
				t.Fatalf("got%s want%s", raw, row.Converted)
			}
			if req.ID != "direct-map-order" {
				if string(raw) != row.Compact {
					t.Fatal("compact", string(raw), row.Compact)
				}
				p, e := pretty(actual)
				if e != nil || p != row.Pretty {
					t.Fatal("pretty", p, row.Pretty, e)
				}
			}
		})
	}
	if e = scanner.Err(); e != nil {
		t.Fatal(e)
	}
	if n != 107 {
		t.Fatal(fmt.Sprintf("missing source direct cases %d", n))
	}
}
