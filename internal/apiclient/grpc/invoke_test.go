package grpcclient

import (
	"context"
	"encoding/json"
	g "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRealUnaryMetadataStatusCancellationAndGuard(t *testing.T) {
	e, _ := New(Options{})
	defer e.Close()
	pool, err := e.compile(context.Background(), sampleProto)
	if err != nil {
		t.Fatal(err)
	}
	method := findMethod(pool, "/demo.Greeter/SayHello")
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := g.NewServer()
	var calls atomic.Int32
	server.RegisterService(&g.ServiceDesc{ServiceName: "demo.Greeter", HandlerType: (*interface{})(nil), Methods: []g.MethodDesc{{MethodName: "SayHello", Handler: func(_ any, ctx context.Context, decode func(any) error, _ g.UnaryServerInterceptor) (any, error) {
		calls.Add(1)
		req := dynamicpb.NewMessage(method.Input())
		if err := decode(req); err != nil {
			return nil, err
		}
		md, _ := metadata.FromIncomingContext(ctx)
		if md.Get("authorization")[0] != "last" {
			return nil, status.Error(codes.Unauthenticated, "bad metadata")
		}
		name := req.Get(method.Input().Fields().ByName("name")).String()
		if name == "deny" {
			return nil, status.Error(codes.PermissionDenied, "no access")
		}
		if name == "wait" {
			<-ctx.Done()
			return nil, status.FromContextError(ctx.Err()).Err()
		}
		g.SetHeader(ctx, metadata.Pairs("x-initial", "yes"))
		g.SetTrailer(ctx, metadata.Pairs("x-final", "done"))
		out := dynamicpb.NewMessage(method.Output())
		out.Set(method.Output().Fields().ByName("message"), protoreflect.ValueOfString("hello "+name))
		return out, nil
	}}}}, nil)
	go server.Serve(listener)
	defer server.Stop()
	url := "http://" + listener.Addr().String()
	request := InvokeRequest{URL: url, Proto: sampleProto, Method: "/demo.Greeter/SayHello", Body: `{"name":"otto","count":3}`, Headers: []KV{{Key: "Authorization", Value: "first"}, {Key: "authorization", Value: "last"}, {Key: ":authority", Value: "ignored"}}}
	if _, err = e.Invoke(context.Background(), request, Policy{}); err == nil {
		t.Fatal("guard accepted loopback")
	}
	if calls.Load() != 0 {
		t.Fatal("blocked RPC reached peer")
	}
	result, err := e.Invoke(context.Background(), request, Policy{AllowLocal: true})
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	json.Unmarshal([]byte(result.Body), &body)
	if result.Status != 200 || body["message"] != "hello otto" || result.BodyBase64 != "" || result.BodyID != nil || result.SizeBytes != int64(len(result.Body)) || len(result.Trace) != 4 {
		t.Fatal(result)
	}
	foundInitial, foundFinal := false, false
	foundStatus := false
	for _, h := range result.Headers.([]map[string]string) {
		if h["key"] == "grpc-status" && h["value"] == "0" {
			foundStatus = true
		}
		if h["key"] == "x-initial" && h["value"] == "yes" {
			foundInitial = true
		}
		if h["key"] == "x-final" && h["value"] == "done" {
			foundFinal = true
		}
	}
	if !foundInitial || !foundFinal || !foundStatus {
		t.Fatal("tonic unary response merges initial metadata and trailers", result.Headers)
	}
	request.Body = `{"name":"deny"}`
	result, err = e.Invoke(context.Background(), request, Policy{AllowLocal: true})
	if err != nil || result.Status != 500 || !strings.Contains(result.Body, `"grpc_status":7`) || result.StatusText != "gRPC PermissionDenied" {
		t.Fatal(result, err)
	}
	request.Body = `{"name":"wait"}`
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, _ = e.Invoke(ctx, request, Policy{AllowLocal: true})
	if time.Since(started) > time.Second {
		t.Fatal("cancellation did not reach peer")
	}
}

func TestUnaryOwnBudgetReturnsSourceDeadlineResult(t *testing.T) {
	e, _ := New(Options{})
	defer e.Close()
	pool, err := e.compile(context.Background(), sampleProto)
	if err != nil {
		t.Fatal(err)
	}
	method := findMethod(pool, "/demo.Greeter/SayHello")
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := g.NewServer()
	server.RegisterService(&g.ServiceDesc{ServiceName: "demo.Greeter", HandlerType: (*interface{})(nil), Methods: []g.MethodDesc{{MethodName: "SayHello", Handler: func(_ any, ctx context.Context, decode func(any) error, _ g.UnaryServerInterceptor) (any, error) {
		msg := dynamicpb.NewMessage(method.Input())
		if err := decode(msg); err != nil {
			return nil, err
		}
		<-ctx.Done()
		return nil, status.FromContextError(ctx.Err()).Err()
	}}}}, nil)
	go server.Serve(listener)
	defer server.Stop()
	e.callTimeout = 50 * time.Millisecond
	out, err := e.Invoke(context.Background(), InvokeRequest{URL: "http://" + listener.Addr().String(), Proto: sampleProto, Method: "/demo.Greeter/SayHello"}, Policy{AllowLocal: true})
	if err != nil || out.Status != 500 || out.StatusText != "gRPC DeadlineExceeded" || !strings.Contains(out.Body, `"grpc_status":4`) || !strings.Contains(out.Body, "no response within 60s") {
		t.Fatal(out, err)
	}
}
