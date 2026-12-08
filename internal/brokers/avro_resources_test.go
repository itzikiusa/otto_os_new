package brokers

import (
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"sync"
	"testing"
)

func avroTestLong(v int64) []byte { return binary.AppendUvarint(nil, uint64(v<<1)^uint64(v>>63)) }

func TestAvroSourceAllocationGuards(t *testing.T) {
	for _, tc := range []struct {
		name, schema string
		count, size  uint64
	}{
		{"bytes", `"bytes"`, avroMaxAllocation + 1, 1},
		{"string", `"string"`, avroMaxAllocation + 1, 1},
		{"array", `{"type":"array","items":"null"}`, avroMaxAllocation/56 + 1, 56},
		{"map", `{"type":"map","values":"null"}`, avroMaxAllocation/80 + 1, 80},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, used, e := decodeAvroDatum(tc.schema, avroTestLong(int64(tc.count)))
			want := allocation(tc.count * tc.size).Error()
			if e == nil || e.Error() != want {
				t.Fatalf("got %v want %s", e, want)
			}
			if used != uint64(len(avroTestLong(int64(tc.count)))) {
				t.Fatal("consumed", used)
			}
		})
	}
	// Hamba's generic decoder defaults to a smaller one-MiB byte limit. The
	// source allows this datum; use its schema model without that decoder cap.
	b := make([]byte, (1<<20)+1)
	b[len(b)-1] = 255
	input := append(avroTestLong(int64(len(b))), b...)
	v, e := AvroToJSON(`"bytes"`, input)
	if e != nil {
		t.Fatal(e)
	}
	if v != base64.StdEncoding.EncodeToString(b) {
		t.Fatal("large byte value changed")
	}
}

func TestAvroSchemasOwnNamesAndAreConcurrentReadOnly(t *testing.T) {
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			typ := "long"
			body := avroTestLong(int64(i))
			var expected any = int64(i)
			if i%2 == 1 {
				typ = "string"
				text := fmt.Sprint(i)
				body = append(avroTestLong(int64(len(text))), []byte(text)...)
				expected = text
			}
			schema, e := ParseAvroSchema(fmt.Sprintf(`{"type":"record","name":"Same","fields":[{"name":"v","type":%q}]}`, typ))
			if e != nil {
				t.Error(e)
				return
			}
			for j := 0; j < 8; j++ {
				v, e := AvroToJSONWith(schema, body)
				if e != nil {
					t.Error(e)
					return
				}
				raw, e := pretty(v)
				if e != nil {
					t.Error(e)
					return
				}
				want, e := pretty(map[string]any{"v": expected})
				if e != nil || raw != want {
					t.Errorf("got %s want %s: %v", raw, want, e)
				}
			}
		}(i)
	}
	wg.Wait()
}

// This is an oracle writer rejection, not a decoded datum. Keep the control
// accounted without claiming a production encoder exists in the viewer.
func TestSourceAvroWriterControlRetained(t *testing.T) {
	n := 0
	for _, row := range avroOracle(t) {
		if row.WriterError != "" {
			n++
			if row.ID != "roundtrip-writer-type-error" || row.WriterError != "Value does not match schema" {
				t.Fatal(row.ID, row.WriterError)
			}
		}
	}
	if n != 1 {
		t.Fatal("writer controls", n)
	}
}
