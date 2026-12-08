package grpcclient

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	rp "google.golang.org/grpc/reflection/grpc_reflection_v1alpha"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
	"net"
	"os"
	"otto/internal/dbdrivers/testwire"
	"strings"
	"testing"
)

func TestSourceCollectorOriginalInputs(t *testing.T) {
	c := streamCollector{}
	for i := 0; i < 1000; i++ {
		if !c.push(map[string]any{"i": i}) {
			t.Fatal("under message cap")
		}
	}
	if c.truncated {
		t.Fatal("exact cap is not truncated")
	}
	if c.push(map[string]any{"i": "one too many"}) {
		t.Fatal("message cap bypass")
	}
	if !c.truncated || len(c.messages) != 1000 {
		t.Fatal("message cap state")
	}
	c = streamCollector{}
	big := strings.Repeat("x", 5*1024*1024/2)
	if !c.push(big) {
		t.Fatal("first half-cap")
	}
	if c.push(big) {
		t.Fatal("second half-cap")
	}
	if !c.truncated || len(c.messages) != 1 {
		t.Fatal("byte cap state")
	}
}
func TestSourceTLSConfigurationsNativeAndFallback(t *testing.T) {
	_, roots := testwire.Certificate(t, "private-os-anchor.test")
	e, _ := New(Options{SystemRoots: func() (*x509.CertPool, error) { return roots, nil }})
	defer e.Close()
	cfg, err := e.tlsConfig("payments.internal")
	if err != nil || cfg.ServerName != "payments.internal" || cfg.InsecureSkipVerify || len(cfg.RootCAs.Subjects()) != 119 {
		t.Fatal("OS+Mozilla identity trust", cfg, err)
	}
	e.options.SystemRoots = func() (*x509.CertPool, error) { return nil, errors.New("no readable OS roots") }
	cfg, err = e.tlsConfig("")
	if err != nil || len(cfg.RootCAs.Subjects()) != 118 || cfg.ServerName != "" {
		t.Fatal("Mozilla-only fallback", cfg, err)
	}
}
func TestSourceReflectionWireAndDynamicRoundTrip(t *testing.T) {
	r := &rp.ServerReflectionRequest{MessageRequest: &rp.ServerReflectionRequest_ListServices{ListServices: "*"}}
	data, err := proto.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	back := new(rp.ServerReflectionRequest)
	if err = proto.Unmarshal(data, back); err != nil || back.GetListServices() != "*" {
		t.Fatal(back, err)
	}
	e, _ := New(Options{})
	defer e.Close()
	pool, err := e.compile(context.Background(), sampleProto)
	if err != nil {
		t.Fatal(err)
	}
	if findMethod(pool, "/demo.Greeter/SayHello").Name() != "SayHello" || findMethod(pool, "/demo.Greeter/Nope") != nil {
		t.Fatal("method lookup")
	}
	m := findMethod(pool, "/demo.Greeter/SayHello")
	msg := dynamicpb.NewMessage(m.Input())
	if err = protojson.Unmarshal([]byte(`{"name":"otto","count":3}`), msg); err != nil {
		t.Fatal(err)
	}
	data, err = proto.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	decoded := dynamicpb.NewMessage(m.Input())
	if err = proto.Unmarshal(data, decoded); err != nil {
		t.Fatal(err)
	}
	data, err = protojson.Marshal(decoded)
	if err != nil {
		t.Fatal(err)
	}
	var value map[string]any
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.UseNumber()
	err = decoder.Decode(&value)
	if err != nil || value["name"] != "otto" || value["count"] != json.Number("3") {
		t.Fatal(value, err)
	}
}
func TestSourceJSONUnicodeAndLiteralBackslash(t *testing.T) {
	v := map[string]string{"literal": `\u2028`, "unicode": "<>&\u2028\u2029"}
	b, err := sourceJSON(v, false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `\u003c`) || !strings.Contains(string(b), "<>&\u2028\u2029") {
		t.Fatal(string(b))
	}
	var back map[string]string
	if err = json.Unmarshal(b, &back); err != nil || back["literal"] != v["literal"] || back["unicode"] != v["unicode"] {
		t.Fatal(back, err)
	}
}

func TestSourceReflectionProtoCompilesAndFiltersItsOwnService(t *testing.T) {
	raw, err := os.ReadFile("testdata/reflection.proto")
	if err != nil {
		t.Fatal(err)
	}
	e, _ := New(Options{})
	defer e.Close()
	pool, err := e.compile(context.Background(), string(raw))
	if err != nil {
		t.Fatal(err)
	}
	d, err := pool.files.FindDescriptorByName("grpc.reflection.v1alpha.ServerReflectionRequest")
	if err != nil {
		t.Fatal(err)
	}
	desc := d.(protoreflect.MessageDescriptor)
	msg := dynamicpb.NewMessage(desc)
	field := desc.Fields().ByName("list_services")
	msg.Set(field, protoreflect.ValueOfString("*"))
	encoded, err := proto.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	back := dynamicpb.NewMessage(desc)
	if err = proto.Unmarshal(encoded, back); err != nil {
		t.Fatal(err)
	}
	if back.Get(field).String() != "*" {
		t.Fatal("reflection list request roundtrip")
	}
	if len(describePool(pool).Services) != 0 {
		t.Fatal("reflection service exposed")
	}
}

func TestOriginalEndpointPlansWithoutNetwork(t *testing.T) {
	e, _ := New(Options{})
	defer e.Close()
	ctx := context.Background()
	if _, err := e.endpoint(ctx, "grpc://127.0.0.1:50051", false); err == nil {
		t.Fatal("guarded loopback accepted")
	}
	if _, err := e.endpoint(ctx, "http://[::1]:50051", false); err == nil {
		t.Fatal("guarded IPv6 loopback accepted")
	}
	if _, err := e.endpoint(ctx, "grpc://127.0.0.1:50051", true); err != nil {
		t.Fatal("local opt-in rejected", err)
	}
	p, err := e.endpoint(ctx, "grpc://8.8.8.8:50051", false)
	if err != nil {
		t.Fatal(err)
	}
	if p.Scheme != "http" {
		t.Fatal("grpc scheme not normalized")
	}
	host, port, err := net.SplitHostPort(p.Address)
	if err != nil {
		t.Fatal(err)
	}
	if host != "8.8.8.8" {
		t.Fatal("vetted address lost")
	}
	if port != "50051" {
		t.Fatal("explicit port lost")
	}
	p, err = e.endpoint(ctx, "grpcs://8.8.8.8", false)
	if err != nil {
		t.Fatal(err)
	}
	if p.Scheme != "https" {
		t.Fatal("grpcs TLS scheme not normalized")
	}
	_, port, err = net.SplitHostPort(p.Address)
	if err != nil {
		t.Fatal(err)
	}
	if port != "443" {
		t.Fatal("grpcs default port lost")
	}
}

func TestSourceOracleSkeletonExact(t *testing.T) {
	source, err := os.ReadFile("testdata/json-oracle.proto")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("testdata/json-oracle-source.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	var oracle struct{ Skeleton string }
	if err = json.Unmarshal(bytes.SplitN(raw, []byte{'\n'}, 2)[0], &oracle); err != nil {
		t.Fatal(err)
	}
	e, _ := New(Options{})
	defer e.Close()
	r, err := e.Describe(context.Background(), DescribeRequest{Proto: string(source)})
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Services[0].Methods[0].InputSchema; got != oracle.Skeleton {
		t.Errorf("exact source field-order/depth skeleton differs\n got: %s\nwant: %s", got, oracle.Skeleton)
	}
}
