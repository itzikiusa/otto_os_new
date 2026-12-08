package orderedjson

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"github.com/itzikiusa/otto-plugin-connectors/internal/serdejson"
	"strconv"
	"testing"
)

func TestDecodedNumberSerializationDoesNotParseMaterializedValueAgain(t *testing.T) {
	seed := uint64(0x5edebad)
	for i := 0; i < 1000; i++ {
		seed ^= seed << 13
		seed ^= seed >> 7
		seed ^= seed << 17
		value := math.Float64frombits(seed)
		if math.IsNaN(value) || math.IsInf(value, 0) {
			continue
		}
		raw := strconv.FormatFloat(value, 'g', -1, 64)
		want, err := serdejson.NormalizeNumber(raw)
		if err != nil {
			continue
		}
		decoded, err := Decode([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		got, err := Marshal(decoded)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != string(want) {
			t.Fatalf("source materialization must happen once: input%s once%s encoded%s", raw, want, got)
		}
	}
}

// These rows were emitted by the existing pinned serde fixture binary, not Go.
func TestDecodedNumberMatchesPinnedSourceOracle(t *testing.T) {
	raw, err := os.ReadFile("testdata/numbers-source.ndjson")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != "122ab586c7eec404a9be2a0ab3a17732d5d5f14309c1c79e61ed6fd1d405e9e8" {
		t.Fatal("source oracle changed")
	}
	inputs, err := os.ReadFile("testdata/number-inputs.ndjson")
	if err != nil {
		t.Fatal(err)
	}
	rows := bytes.Split(bytes.TrimSpace(raw), []byte{'\n'})
	for i, input := range bytes.Split(bytes.TrimSpace(inputs), []byte{'\n'}) {
		var in struct {
			Bytes []byte `json:"bytes"`
		}
		if err := json.Unmarshal(input, &in); err != nil {
			t.Fatal(err)
		}
		var out struct {
			Result struct {
				Category string          `json:"category"`
				Value    json.RawMessage `json:"value"`
			} `json:"result"`
		}
		if err := json.Unmarshal(rows[i], &out); err != nil {
			t.Fatal(err)
		}
		if out.Result.Category != "ok" {
			t.Fatal("unexpected source error")
		}
		value, err := Decode(in.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		got, err := Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, out.Result.Value) {
			t.Fatalf("row%d got%s source%s", i, got, out.Result.Value)
		}
		field, _ := value.(*Object).Get("value")
		if i == 3 {
			if _, ok := field.(json.Number); !ok {
				t.Fatalf("source u64 kind lost: %T", field)
			}
		} else {
			if _, ok := field.(float64); !ok {
				t.Fatalf("source f64 kind lost: %T", field)
			}
		}
	}
}
