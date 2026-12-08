package jsoncodec

import (
	"bufio"
	"encoding/json"
	"google.golang.org/protobuf/reflect/protoreflect"
	"os"
	"testing"
)

func TestSourceWireDecodeErrors(t *testing.T) {
	desc, resolver := oracleDescriptors(t)
	input, err := os.Open("../testdata/wire-oracle-input.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	wires := map[string][]byte{}
	scan := bufio.NewScanner(input)
	for scan.Scan() {
		var row struct {
			ID   string
			Wire []byte `json:"wire_bytes"`
		}
		if err := json.Unmarshal(scan.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		wires[row.ID] = row.Wire
	}
	if err := scan.Err(); err != nil {
		t.Fatal(err)
	}
	source, err := os.Open("../testdata/wire-oracle-source.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	scan = bufio.NewScanner(source)
	count := 0
	for scan.Scan() {
		var row struct {
			ID, Error string
			Accepted  bool
		}
		if err := json.Unmarshal(scan.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		count++
		t.Run(row.ID, func(t *testing.T) {
			_, err := DecodeWire(desc, wires[row.ID], resolver)
			if row.Accepted || err == nil || err.Error() != row.Error {
				t.Fatalf("got %v want %s", err, row.Error)
			}
		})
	}
	if err := scan.Err(); err != nil {
		t.Fatal(err)
	}
	if count != 8 {
		t.Fatal(count)
	}
}

func TestSourceWireNoncanonical(t *testing.T) {
	desc, resolver := oracleDescriptors(t)
	testWireCorpus(t, "wire-noncanonical", 34, desc, resolver)
}
func TestSourceWireProto2(t *testing.T) {
	raw, err := os.ReadFile("../testdata/wire-proto2.proto")
	if err != nil {
		t.Fatal(err)
	}
	desc, resolver := compileTestMessage(t, string(raw), "oracle.Message")
	testWireCorpus(t, "wire-proto2", 8, desc, resolver)
}
func testWireCorpus(t *testing.T, name string, want int, desc protoreflect.MessageDescriptor, resolver Resolver) {
	t.Helper()
	input, err := os.Open("../testdata/" + name + "-input.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	wires := map[string][]byte{}
	scan := bufio.NewScanner(input)
	scan.Buffer(make([]byte, 4096), 4<<20)
	for scan.Scan() {
		var row struct {
			ID   string
			Wire []byte `json:"wire_bytes"`
		}
		if err := json.Unmarshal(scan.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		wires[row.ID] = row.Wire
	}
	if err := scan.Err(); err != nil {
		t.Fatal(err)
	}
	source, err := os.Open("../testdata/" + name + "-source.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	scan = bufio.NewScanner(source)
	scan.Buffer(make([]byte, 4096), 4<<20)
	count := 0
	for scan.Scan() {
		var row struct {
			ID, Error, Pretty string
			ValueJSON         string `json:"value_json"`
			Accepted          bool
		}
		if err := json.Unmarshal(scan.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		count++
		t.Run(row.ID, func(t *testing.T) {
			m, err := DecodeWire(desc, wires[row.ID], resolver)
			if !row.Accepted {
				if err == nil || err.Error() != row.Error {
					t.Fatalf("got %v want %s", err, row.Error)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			pretty, err := Pretty(m, resolver)
			if err != nil || pretty != row.Pretty {
				t.Fatalf("Pretty %q,%v want %q", pretty, err, row.Pretty)
			}
			value, err := ValueJSON(m, resolver)
			if err != nil || string(value) != row.ValueJSON {
				t.Fatalf("Value %s,%v want %s", value, err, row.ValueJSON)
			}
		})
	}
	if err := scan.Err(); err != nil {
		t.Fatal(err)
	}
	if count != want {
		t.Fatal(count)
	}
}
