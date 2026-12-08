package jsoncodec

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/bufbuild/protocompile"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"
)

func oracleDescriptors(t *testing.T) (protoreflect.MessageDescriptor, *dynamicpb.Types) {
	t.Helper()
	raw, err := os.ReadFile("../testdata/json-oracle.proto")
	if err != nil {
		t.Fatal(err)
	}
	compiler := protocompile.Compiler{Resolver: protocompile.WithStandardImports(&protocompile.SourceResolver{Accessor: protocompile.SourceAccessorFromMap(map[string]string{"oracle.proto": string(raw)})})}
	files, err := compiler.Compile(context.Background(), "oracle.proto")
	if err != nil {
		t.Fatal(err)
	}
	registry := new(protoregistry.Files)
	var add func(protoreflect.FileDescriptor)
	add = func(file protoreflect.FileDescriptor) {
		if _, err := registry.FindFileByPath(file.Path()); err == nil {
			return
		}
		for i := 0; i < file.Imports().Len(); i++ {
			add(file.Imports().Get(i).FileDescriptor)
		}
		if err := registry.RegisterFile(file); err != nil {
			t.Fatal(err)
		}
	}
	add(files[0])
	return files[0].Messages().ByName("Message"), dynamicpb.NewTypes(registry)
}
func TestSourceProstReflectJSONOracle(t *testing.T) {
	descriptor, resolver := oracleDescriptors(t)
	testOracleCorpus(t, descriptor, resolver, "../testdata/json-oracle-input.jsonl", "../testdata/json-oracle-source.jsonl", 106)
}
func testOracleCorpus(t *testing.T, descriptor protoreflect.MessageDescriptor, resolver *dynamicpb.Types, inputPath, sourcePath string, count int) {
	t.Helper()
	input, err := os.Open(inputPath)
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	bodies := map[string]string{}
	scanner := bufio.NewScanner(input)
	for scanner.Scan() {
		var row struct{ ID, Body string }
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		bodies[row.ID] = row.Body
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	scanner = bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 4096), 1024*1024)
	rows, codecRows, hostBoundary := 0, 0, 0
	for scanner.Scan() {
		var row struct {
			ID, Mode, Stage, Error, Pretty string
			Accepted                       bool
			EffectiveBody                  string `json:"effective_body"`
			ValueJSON                      string `json:"value_json"`
			RoundtripPretty                string `json:"roundtrip_pretty"`
			Wire                           []byte `json:"wire_bytes"`
			WireRoundtripError             string `json:"wire_roundtrip_error"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		rows++
		t.Run(row.ID+"/"+row.Mode, func(t *testing.T) {
			if row.Stage == "host-json" {
				hostBoundary++
				if row.Mode != "host-no-vars" || row.Accepted {
					t.Fatal("invalid host boundary fixture")
				}
				t.Log("host JSON rejection precedes codec invocation; parent-owned preprocessing boundary")
				return
			}
			codecRows++
			body := bodies[row.ID]
			if row.Mode == "host-no-vars" {
				body = row.EffectiveBody
			}
			message, err := Decode(descriptor, []byte(body), resolver)
			if !row.Accepted {
				want := strings.TrimPrefix(row.Error, "invalid: request JSON does not match message: ")
				if err == nil || err.Error() != want {
					t.Fatalf("source rejection\n got: %v\nwant: %s", err, want)
				}
				return
			}
			if err != nil {
				t.Fatalf("source accepted: %v", err)
			}
			pretty, err := Pretty(message, resolver)
			if err != nil || oracleOutput(row.ID, pretty) != oracleOutput(row.ID, row.Pretty) {
				t.Errorf("source pretty\n got: %s (%v)\nwant: %s", pretty, err, row.Pretty)
			}
			value, err := ValueJSON(message, resolver)
			if err != nil || oracleOutput(row.ID, string(value)) != oracleOutput(row.ID, row.ValueJSON) {
				t.Errorf("source materialized Value\n got: %s (%v)\nwant: %s", value, err, row.ValueJSON)
			}
			expected := dynamicpb.NewMessage(descriptor)
			if err := proto.Unmarshal(row.Wire, expected); err != nil {
				t.Fatal(err)
			}
			if !proto.Equal(semanticMessage(t, message, resolver), semanticMessage(t, expected, resolver)) {
				t.Errorf("decoded fields differ from actual Rust protobuf wire")
			}
			if row.WireRoundtripError != "" {
				t.Logf("source request JSON accepted; separate prost wire roundtrip fails: %s", row.WireRoundtripError)
				return
			}
			wire, err := proto.Marshal(message)
			if err != nil {
				t.Fatal(err)
			}
			roundtrip := dynamicpb.NewMessage(descriptor)
			if err := proto.Unmarshal(wire, roundtrip); err != nil {
				t.Fatal(err)
			}
			got, err := Pretty(roundtrip, resolver)
			if err != nil || oracleOutput(row.ID, got) != oracleOutput(row.ID, row.RoundtripPretty) {
				t.Errorf("source roundtrip\n got: %s (%v)\nwant: %s", got, err, row.RoundtripPretty)
			}
		})
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if rows != count || codecRows+hostBoundary != count {
		t.Fatal(rows, codecRows, hostBoundary)
	}
	t.Logf("source rows=%d codec rows=%d parent host rejections=%d", rows, codecRows, hostBoundary)
}

// Only this corpus's ordinary protobuf Map is randomized by Rust HashMap.
// Eight independent source processes demonstrated both orders (root report
// grpc-source-map-order-replays.json). Stable field/WKT/scalar text is untouched.
func oracleOutput(id, text string) string {
	if id != "map" {
		return text
	}
	text = strings.ReplaceAll(text, `"b":"2","a":"1"`, `"a":"1","b":"2"`)
	return strings.ReplaceAll(text, "    \"b\": \"2\",\n    \"a\": \"1\"", "    \"a\": \"1\",\n    \"b\": \"2\"")
}

func TestSourceAdditionalOracleCorpora(t *testing.T) {
	for _, corpus := range []struct {
		name, protoPath string
		rows            int
	}{{"adversarial", "testdata/adversarial.proto", 116}, {"buffered", "../testdata/json-oracle.proto", 16}, {"numeric", "../testdata/json-oracle.proto", 120}} {
		t.Run(corpus.name, func(t *testing.T) {
			source, err := os.ReadFile(corpus.protoPath)
			if err != nil {
				t.Fatal(err)
			}
			descriptor, resolver := compileTestMessage(t, string(source), "oracle.Message")
			testOracleCorpus(t, descriptor, resolver, "testdata/"+corpus.name+"-input.jsonl", "testdata/"+corpus.name+"-source.jsonl", corpus.rows)
		})
	}
}
