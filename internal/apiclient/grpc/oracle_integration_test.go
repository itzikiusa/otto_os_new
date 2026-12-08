package grpcclient

import (
	"bufio"
	"context"
	"encoding/json"
	g "google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
	"net"
	"os"
	"otto/internal/orderedjson"
	"sort"
	"testing"
)

func TestSourceOracleActualInvokeDifferential(t *testing.T) {
	testSourceOracleActualInvokeCorpus(t, "testdata/json-oracle.proto", "testdata/json-oracle-input.jsonl", "testdata/json-oracle-source.jsonl", 106)
}
func TestSourceAdditionalOracleActualInvoke(t *testing.T) {
	for _, c := range []struct {
		name, proto string
		rows        int
	}{{"adversarial", "jsoncodec/testdata/adversarial.proto", 116}, {"buffered", "testdata/json-oracle.proto", 16}, {"numeric", "testdata/json-oracle.proto", 120}} {
		t.Run(c.name, func(t *testing.T) {
			testSourceOracleActualInvokeCorpus(t, c.proto, "jsoncodec/testdata/"+c.name+"-input.jsonl", "jsoncodec/testdata/"+c.name+"-source.jsonl", c.rows)
		})
	}
}
func testSourceOracleActualInvokeCorpus(t *testing.T, protoPath, inputPath, sourcePath string, expectedRows int) {
	t.Helper()
	protoText, err := os.ReadFile(protoPath)
	if err != nil {
		t.Fatal(err)
	}
	input, err := os.Open(inputPath)
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	bodies := map[string]string{}
	scan := bufio.NewScanner(input)
	for scan.Scan() {
		var r struct{ ID, Body string }
		if err := json.Unmarshal(scan.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		bodies[r.ID] = r.Body
	}
	if err := scan.Err(); err != nil {
		t.Fatal(err)
	}
	e, _ := New(Options{})
	defer e.Close()
	p, err := e.compile(context.Background(), string(protoText))
	if err != nil {
		t.Fatal(err)
	}
	m := findMethod(p, "/oracle.Service/Call")
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := g.NewServer()
	server.RegisterService(&g.ServiceDesc{ServiceName: "oracle.Service", HandlerType: (*interface{})(nil), Methods: []g.MethodDesc{{MethodName: "Call", Handler: func(_ any, ctx context.Context, decode func(any) error, _ g.UnaryServerInterceptor) (any, error) {
		in := dynamicpb.NewMessage(m.Input())
		if err := decode(in); err != nil {
			return nil, err
		}
		return proto.Clone(in), nil
	}}}}, nil)
	go server.Serve(l)
	defer server.Stop()
	f, err := os.Open(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	scan = bufio.NewScanner(f)
	scan.Buffer(make([]byte, 4096), 1024*1024)
	rows := 0
	for scan.Scan() {
		var r struct {
			ID, Mode, Stage, Error, EffectiveBody, Pretty string
			Accepted                                      bool
			RoundtripPretty                               *string `json:"roundtrip_pretty"`
			WireRoundtripError                            string  `json:"wire_roundtrip_error"`
		}
		if err := json.Unmarshal(scan.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		// snake_case is intentional: bind fields separately rather than Go casefold aliases.
		var raw map[string]json.RawMessage
		json.Unmarshal(scan.Bytes(), &raw)
		json.Unmarshal(raw["effective_body"], &r.EffectiveBody)
		rows++
		t.Run(r.ID+"/"+r.Mode, func(t *testing.T) {
			if r.Stage == "host-json" {
				t.Skip("parent host preprocessing obligation; leaf must not parse before caller")
			}
			body := bodies[r.ID]
			if r.Mode == "host-no-vars" {
				body = r.EffectiveBody
			}
			out, err := e.Invoke(context.Background(), InvokeRequest{URL: "http://" + l.Addr().String(), Proto: string(protoText), Method: "/oracle.Service/Call", Body: body}, Policy{AllowLocal: true})
			if r.Accepted {
				if r.WireRoundtripError != "" {
					var wire struct {
						Code    int    `json:"grpc_status"`
						Message string `json:"message"`
					}
					json.Unmarshal([]byte(out.Body), &wire)
					if err != nil || out.Status != 500 || wire.Code != 13 || wire.Message != r.WireRoundtripError {
						t.Errorf("source accepted JSON but echo wire must reject: %v status%d code%d got%q want%q", err, out.Status, wire.Code, wire.Message, r.WireRoundtripError)
					}
					return
				}
				if r.RoundtripPretty != nil {
					r.Pretty = *r.RoundtripPretty
				}
				if err != nil || out.Status != 200 {
					t.Fatalf("source accepts, engine rejects: %v %#v", err, out)
				}
				if normalizeOracleOrdinaryMap(r.ID, out.Body) != normalizeOracleOrdinaryMap(r.ID, r.Pretty) {
					t.Errorf("exact source JSON differs\n got: %s\nwant: %s", out.Body, r.Pretty)
				}
			} else if err == nil {
				t.Errorf("source rejects %q; engine accepts %#v", r.Error, out)
			} else if err.Error() != r.Error {
				t.Errorf("typed source error differs\n got: %s\nwant: %s", err, r.Error)
			}
		})
	}
	if err := scan.Err(); err != nil {
		t.Fatal(err)
	}
	if rows != expectedRows {
		t.Fatal("oracle rows", rows)
	}
}

// The coordinator replayed the exact source eight times and proved only the
// ordinary protobuf Map's entry iteration is randomized. Keep every other
// lexical JSON assertion exact, including field order, scalar tokens and WKT.
func normalizeOracleOrdinaryMap(id, text string) string {
	if id != "map" {
		return text
	}
	v, err := orderedjson.Decode([]byte(text))
	if err != nil {
		return text
	}
	object, ok := v.(*orderedjson.Object)
	if !ok {
		return text
	}
	values, ok := object.Get("values")
	if !ok {
		return text
	}
	entries, ok := values.(*orderedjson.Object)
	if !ok {
		return text
	}
	keys := []string{}
	entries.Range(func(k string, _ any) bool { keys = append(keys, k); return true })
	sort.Strings(keys)
	sorted := orderedjson.New()
	for _, k := range keys {
		v, _ := entries.Get(k)
		sorted.Set(k, v)
	}
	object.Set("values", sorted)
	normalized, err := sourceJSON(object, true)
	if err != nil {
		return text
	}
	return string(normalized)
}

func TestSourceOracleStreamUsesWidenedValueWithoutLosingOrder(t *testing.T) {
	raw, err := os.ReadFile("testdata/json-oracle.proto")
	if err != nil {
		t.Fatal(err)
	}
	source := string(raw) + `service Watcher {rpc Watch(Message)returns(stream Message);}`
	e, _ := New(Options{})
	defer e.Close()
	pool, err := e.compile(context.Background(), source)
	if err != nil {
		t.Fatal(err)
	}
	method := findMethod(pool, "/oracle.Watcher/Watch")
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := g.NewServer()
	server.RegisterService(&g.ServiceDesc{ServiceName: "oracle.Watcher", HandlerType: (*interface{})(nil), Streams: []g.StreamDesc{{StreamName: "Watch", ServerStreams: true, Handler: func(_ any, stream g.ServerStream) error {
		request := dynamicpb.NewMessage(method.Input())
		if err := stream.RecvMsg(request); err != nil {
			return err
		}
		response := dynamicpb.NewMessage(method.Output())
		fields := method.Output().Fields()
		response.Set(fields.ByName("text"), protoreflect.ValueOfString("otto"))
		response.Set(fields.ByName("wide"), protoreflect.ValueOfInt64(9223372036854775807))
		response.Set(fields.ByName("float_value"), protoreflect.ValueOfFloat32(0.1))
		return stream.SendMsg(response)
	}}}}, nil)
	go server.Serve(listener)
	defer server.Stop()
	out, err := e.Invoke(context.Background(), InvokeRequest{URL: "http://" + listener.Addr().String(), Proto: source, Method: "/oracle.Watcher/Watch"}, Policy{AllowLocal: true})
	want := "[\n  {\n    \"text\": \"otto\",\n    \"wide\": \"9223372036854775807\",\n    \"floatValue\": 0.10000000149011612\n  }\n]"
	if err != nil || out.Status != 200 || out.Truncated || out.Body != want {
		t.Errorf("source stream Value differs: %v\n got:%s\nwant:%s", err, out.Body, want)
	}
}
