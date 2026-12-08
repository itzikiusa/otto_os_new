package grpcclient

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"testing"
)

func TestSourceMalformedWireOracleActualRPC(t *testing.T) {
	testSourceWireOracleCorpus(t, "testdata/json-oracle.proto", "wire-oracle", 8)
}
func TestSourceNoncanonicalWireOracleActualRPC(t *testing.T) {
	for _, c := range []struct {
		name, proto string
		rows        int
	}{{"wire-noncanonical", "testdata/json-oracle.proto", 34}, {"wire-proto2", "testdata/wire-proto2.proto", 8}} {
		t.Run(c.name, func(t *testing.T) { testSourceWireOracleCorpus(t, c.proto, c.name, c.rows) })
	}
}
func testSourceWireOracleCorpus(t *testing.T, protoPath, corpus string, expectedRows int) {
	t.Helper()
	source, err := os.ReadFile(protoPath)
	if err != nil {
		t.Fatal(err)
	}
	inputs, err := os.Open("testdata/" + corpus + "-input.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer inputs.Close()
	bytesByID := map[string][]byte{}
	scanner := bufio.NewScanner(inputs)
	for scanner.Scan() {
		var row struct {
			ID   string
			Wire []byte `json:"wire_bytes"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		bytesByID[row.ID] = row.Wire
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	golden, err := os.Open("testdata/" + corpus + "-source.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer golden.Close()
	e, _ := New(Options{})
	defer e.Close()
	scanner = bufio.NewScanner(golden)
	rows := 0
	for scanner.Scan() {
		var row struct {
			ID, Error, Pretty string
			Accepted          bool
		}
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		rows++
		t.Run(row.ID, func(t *testing.T) {
			wire, ok := bytesByID[row.ID]
			if !ok {
				t.Fatal("source fixture has no input", row.ID)
			}
			endpoint := rawRPCPeer(t, func(w http.ResponseWriter, r *http.Request) {
				io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Type", "application/grpc")
				w.Header().Set("Trailer", "grpc-status")
				w.Write(wireFrame(wire))
				w.Header().Set("grpc-status", "0")
			})
			out, err := e.Invoke(context.Background(), InvokeRequest{URL: endpoint, Proto: string(source), Method: "/oracle.Service/Call", Body: `{"text":"otto"}`}, Policy{AllowLocal: true})
			if row.Accepted {
				if err != nil || out.Status != 200 || out.Body != row.Pretty {
					t.Errorf("source positive-wire mismatch: %v status%d\n got:%s\nwant:%s", err, out.Status, out.Body, row.Pretty)
				}
				return
			}
			var result struct {
				Code    int    `json:"grpc_status"`
				Message string `json:"message"`
			}
			json.Unmarshal([]byte(out.Body), &result)
			if err != nil || out.Status != 500 || result.Code != 13 || result.Message != row.Error {
				t.Errorf("source malformed-wire mismatch: %v status%d code%d\n got:%s\nwant:%s", err, out.Status, result.Code, result.Message, row.Error)
			}
		})
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if rows != expectedRows {
		t.Fatal("source invalid wire rows", rows)
	}
}
