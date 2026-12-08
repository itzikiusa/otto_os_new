package grpcclient

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

const sampleProto = `syntax="proto3";package demo;message HelloRequest{string name=1;int32 count=2;}message HelloReply{string message=1;repeated string tags=3;}service Greeter{rpc SayHello(HelloRequest)returns(HelloReply);}`

func TestDescribeSourceServicesSkeletonAndCache(t *testing.T) {
	e, err := New(Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	for i := 0; i < 2; i++ {
		out, err := e.Describe(context.Background(), DescribeRequest{Proto: sampleProto})
		if err != nil {
			t.Fatal(err)
		}
		if len(out.Services) != 1 || out.Services[0].Name != "demo.Greeter" || len(out.Services[0].Methods) != 1 {
			t.Fatal(out)
		}
		m := out.Services[0].Methods[0]
		if m.Name != "SayHello" || m.Full != "/demo.Greeter/SayHello" || m.InputType != "demo.HelloRequest" || m.OutputType != "demo.HelloReply" || m.ClientStreaming || m.ServerStreaming {
			t.Fatal(m)
		}
		var v map[string]any
		decoder := json.NewDecoder(strings.NewReader(m.InputSchema))
		decoder.UseNumber()
		err = decoder.Decode(&v)
		if err != nil || v["name"] != "" || v["count"] != json.Number("0") {
			t.Fatal(v, err)
		}
	}
	if _, ok := e.pools.get("proto:" + shaKey(sampleProto)); !ok {
		t.Fatal("compiled pool missing from cache")
	}
	if e.compiles.Load() != 1 {
		t.Fatal("proto was recompiled")
	}
}
func TestDescribeValidationRecursiveSkeletonAndStandardImports(t *testing.T) {
	e, _ := New(Options{})
	defer e.Close()
	for _, proto := range []string{"", " ", "broken", "syntax=\"proto3\";import \"/etc/passwd\";"} {
		_, err := e.Describe(context.Background(), DescribeRequest{Proto: proto})
		if err == nil {
			t.Fatal("invalid proto accepted", proto)
		}
	}
	p := `syntax="proto3";package a;import "google/protobuf/timestamp.proto";message A{A child=1; repeated A xs=2;map<string,int64> values=3;bytes data=4;bool ok=5;google.protobuf.Timestamp at=6;}service S{rpc Read(A)returns(A);rpc Send(stream A)returns(A);rpc Watch(A)returns(stream A);}`
	out, err := e.Describe(context.Background(), DescribeRequest{Proto: p})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Services[0].Methods) != 3 || !out.Services[0].Methods[1].ClientStreaming || !out.Services[0].Methods[2].ServerStreaming {
		t.Fatal(out)
	}
	var v map[string]any
	json.Unmarshal([]byte(out.Services[0].Methods[0].InputSchema), &v)
	for i := 0; i < 4; i++ {
		v = v["child"].(map[string]any)
	}
	if len(v) != 0 {
		t.Fatal("recursion not bounded")
	}
}
func TestInvokeRejectsUnknownAndClientStreamingBeforeDial(t *testing.T) {
	e, _ := New(Options{})
	defer e.Close()
	p := sampleProto + `service Streaming{rpc Send(stream HelloRequest)returns(HelloReply);}`
	for _, tc := range []struct{ method, want string }{{"/demo.Greeter/Nope", "method not found"}, {"/demo.Streaming/Send", "client-streaming gRPC methods are not supported"}} {
		_, err := e.Invoke(context.Background(), InvokeRequest{Proto: p, URL: "http://127.0.0.1:1", Method: tc.method}, Policy{AllowLocal: true})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatal(err)
		}
	}
}
func TestSourceTTLAndHashKeys(t *testing.T) {
	c := newTTL[int](30*time.Millisecond, 2)
	c.put("a", 1)
	c.put("b", 2)
	c.put("c", 3)
	if len(c.values) != 2 {
		t.Fatal("not bounded")
	}
	time.Sleep(50 * time.Millisecond)
	if _, ok := c.get("c"); ok {
		t.Fatal("not expired")
	}
	if reflectKey("https://a", nil, false) == reflectKey("https://a", nil, true) || shaKey("ab", "c") == shaKey("a", "bc") {
		t.Fatal("ambiguous key")
	}
}
func TestWireSourceDefaultsAndCase(t *testing.T) {
	var r InvokeRequest
	if err := json.Unmarshal([]byte(`{"url":"http://a","method":"/S/M"}`), &r); err != nil || r.Proto != "" || r.Body != "" || r.Headers == nil {
		t.Fatal(r, err)
	}
	for _, raw := range []string{`{}`, `{"URL":"x","method":"m"}`, `{"url":"x","method":"m","headers":null}`, `{"url":"x","method":null}`, `{"url":"x","url":"y","method":"m"}`} {
		if json.Unmarshal([]byte(raw), &r) == nil {
			t.Fatal("invalid source shape accepted", raw)
		}
	}
}
