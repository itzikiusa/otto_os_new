//go:build !otto_apiclient_disabled

package apiclient

import (
	"bufio"
	"encoding/json"
	"os"
	"testing"
)

func testGRPCHostOracle(t *testing.T, inputPath, sourcePath string, wantCount int) {
	t.Helper()
	input, e := os.Open(inputPath)
	if e != nil {
		t.Fatal(e)
	}
	defer input.Close()
	bodies := map[string]string{}
	scan := bufio.NewScanner(input)
	for scan.Scan() {
		var row struct{ ID, Body string }
		if e = json.Unmarshal(scan.Bytes(), &row); e != nil {
			t.Fatal(e)
		}
		bodies[row.ID] = row.Body
	}
	if e = scan.Err(); e != nil {
		t.Fatal(e)
	}
	golden, e := os.Open(sourcePath)
	if e != nil {
		t.Fatal(e)
	}
	defer golden.Close()
	scan = bufio.NewScanner(golden)
	scan.Buffer(make([]byte, 4096), 2<<20)
	count := 0
	for scan.Scan() {
		var row struct {
			ID, Mode, Stage, Error string
			EffectiveBody          *string `json:"effective_body"`
		}
		if e = json.Unmarshal(scan.Bytes(), &row); e != nil {
			t.Fatal(e)
		}
		if row.Mode != "host-no-vars" {
			continue
		}
		count++
		t.Run(row.ID, func(t *testing.T) {
			body, e := SubstituteGRPCMessage(bodies[row.ID], map[string]any{})
			if row.Stage == "host-json" {
				if e == nil || e.Error() != row.Error {
					t.Fatalf("source host rejection differs: %v want %s", e, row.Error)
				}
				return
			}
			if e != nil || row.EffectiveBody == nil || body != *row.EffectiveBody {
				t.Fatalf("host Value boundary differs: got %q %v want %v", body, e, row.EffectiveBody)
			}
		})
	}
	if e = scan.Err(); e != nil {
		t.Fatal(e)
	}
	if count != wantCount {
		t.Fatal("source rows omitted", count)
	}
}

func TestGRPCMessageMatchesActualSourceHostOracle(t *testing.T) {
	testGRPCHostOracle(t, "grpc/testdata/json-oracle-input.jsonl", "grpc/testdata/json-oracle-source.jsonl", 53)
}
func TestGRPCMessageMatchesAdditionalActualSourceHostOracles(t *testing.T) {
	for _, c := range []struct {
		name  string
		count int
	}{{"adversarial", 58}, {"buffered", 8}, {"numeric", 60}} {
		t.Run(c.name, func(t *testing.T) {
			testGRPCHostOracle(t, "grpc/jsoncodec/testdata/"+c.name+"-input.jsonl", "grpc/jsoncodec/testdata/"+c.name+"-source.jsonl", c.count)
		})
	}
}
