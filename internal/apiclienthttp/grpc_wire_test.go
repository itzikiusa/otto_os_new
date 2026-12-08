//go:build !otto_apiclient_disabled

package apiclienthttp

import (
	"context"
	"encoding/json"
	g "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/reflection"
	rp "google.golang.org/grpc/reflection/grpc_reflection_v1alpha"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	"net"
	"net/http/httptest"
	"otto/internal/apiclient"
	"strings"
	"sync/atomic"
	"testing"
)

func privateGRPCPeer(t *testing.T) (string, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	fd, e := protodesc.NewFile(&descriptorpb.FileDescriptorProto{Name: proto.String("privatefixture.proto"), Package: proto.String("privatefixture"), Syntax: proto.String("proto3"), MessageType: []*descriptorpb.DescriptorProto{{Name: proto.String("Message"), Field: []*descriptorpb.FieldDescriptorProto{{Name: proto.String("tenant"), JsonName: proto.String("tenant"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()}}}}, Service: []*descriptorpb.ServiceDescriptorProto{{Name: proto.String("Echo"), Method: []*descriptorpb.MethodDescriptorProto{{Name: proto.String("Read"), InputType: proto.String(".privatefixture.Message"), OutputType: proto.String(".privatefixture.Message")}, {Name: proto.String("Watch"), InputType: proto.String(".privatefixture.Message"), OutputType: proto.String(".privatefixture.Message"), ServerStreaming: proto.Bool(true)}}}}}, nil)
	if e != nil {
		t.Fatal(e)
	}
	files := new(protoregistry.Files)
	if e = files.RegisterFile(fd); e != nil {
		t.Fatal(e)
	}
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	calls, reflectionCalls := new(atomic.Int32), new(atomic.Int32)
	server := g.NewServer(g.StreamInterceptor(func(s any, stream g.ServerStream, info *g.StreamServerInfo, next g.StreamHandler) error {
		if strings.HasPrefix(info.FullMethod, "/grpc.reflection.") {
			reflectionCalls.Add(1)
		}
		md, _ := metadata.FromIncomingContext(stream.Context())
		if len(md.Get("authorization")) != 1 || md.Get("authorization")[0] != "Bearer stored-token" {
			t.Error("reflection metadata differs", md)
		}
		return next(s, stream)
	}))
	descriptor := fd.Messages().ByName("Message")
	server.RegisterService(&g.ServiceDesc{ServiceName: "privatefixture.Echo", HandlerType: (*interface{})(nil), Methods: []g.MethodDesc{{MethodName: "Read", Handler: func(_ any, ctx context.Context, decode func(any) error, _ g.UnaryServerInterceptor) (any, error) {
		calls.Add(1)
		request := dynamicpb.NewMessage(descriptor)
		if e := decode(request); e != nil {
			return nil, e
		}
		if request.Get(descriptor.Fields().ByName("tenant")).String() != "override" {
			t.Error("message not resolved")
		}
		md, _ := metadata.FromIncomingContext(ctx)
		if len(md.Get("authorization")) != 1 || md.Get("authorization")[0] != "Bearer stored-token" {
			t.Error("unary metadata differs", md)
		}
		_ = g.SetHeader(ctx, metadata.Pairs("x-secret", "stored-token", "set-cookie", "opaque-cookie"))
		g.SetTrailer(ctx, metadata.Pairs("x-terminal", "done"))
		reply := dynamicpb.NewMessage(descriptor)
		// Echo the actual received credential through protobuf, exercising source
		// human-versus-agent response scrubbing after a real private RPC.
		reply.Set(descriptor.Fields().ByName("tenant"), protoreflect.ValueOfString("stored-token"))
		return reply, nil
	}}}, Streams: []g.StreamDesc{{StreamName: "Watch", ServerStreams: true, Handler: func(_ any, stream g.ServerStream) error {
		calls.Add(1)
		input := dynamicpb.NewMessage(descriptor)
		if e := stream.RecvMsg(input); e != nil {
			return e
		}
		reply := dynamicpb.NewMessage(descriptor)
		reply.Set(descriptor.Fields().ByName("tenant"), protoreflect.ValueOfString("stored-token"))
		if e := stream.SendMsg(reply); e != nil {
			return e
		}
		if input.Get(descriptor.Fields().ByName("tenant")).String() == "fail" {
			return status.Error(codes.PermissionDenied, "stored-token terminal")
		}
		return stream.SendMsg(reply)
	}}}}, nil)
	rp.RegisterServerReflectionServer(server, reflection.NewServer(reflection.ServerOptions{Services: server, DescriptorResolver: files, ExtensionResolver: new(protoregistry.Types)}))
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(listener) }()
	t.Cleanup(func() { server.Stop(); listener.Close(); <-done })
	return "http://" + listener.Addr().String(), calls, reflectionCalls
}
func TestGRPCHTTPActualPrivateMetadataReflectionSecretPolicyAndCache(t *testing.T) {
	f := setupGRPCHTTP(t)
	url, calls, reflections := privateGRPCPeer(t)
	ctx := context.Background()
	repo := apiclient.NewRepository(f.store)
	keys := []string{"token"}
	env, e := repo.SaveEnvironment(ctx, "w", "", apiclient.UpsertEnvironment{Name: "dev", Variables: map[string]any{"host": url, "tenant": "plain"}, SecretKeys: &keys, SecretValues: map[string]string{"token": "stored-token"}}, f.secrets)
	if e != nil {
		t.Fatal(e)
	}
	request := map[string]any{"url": "{{host}}", "proto": grpcProto, "method": "/privatefixture.Echo/Read", "body": `{"tenant":"{{tenant}}"}`, "headers": []map[string]string{{"key": "authorization", "value": "Bearer {{token}}"}}, "environment_id": env.ID, "vars": map[string]any{"tenant": "override"}, "allow_local": true}
	invoke := "/api/v1/workspaces/w/api-client/grpc/invoke"
	send := func(agent bool) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(request)
		r := httptest.NewRequest("POST", invoke, strings.NewReader(string(raw)))
		r.Header.Set("Content-Type", "application/json")
		if agent {
			r.Header.Set("X-Otto-Agent", "fixture")
		}
		w := httptest.NewRecorder()
		f.handler.ServeHTTP(w, r)
		return w
	}
	if w := send(false); w.Code != 409 || calls.Load() != 0 {
		t.Fatal("unbound secret reached peer", w.Code, w.Body.String())
	}
	request["confirm_new_host"] = true
	if w := send(true); w.Code != 409 || calls.Load() != 0 {
		t.Fatal("agent self-confirmed", w.Code, w.Body.String())
	}
	if w := send(false); w.Code != 400 || calls.Load() != 0 {
		t.Fatal("body allow_local overrode actual setting", w.Code, w.Body.String())
	}
	if _, e = f.store.Writer.Exec(`UPDATE workspaces SET settings_json='{"api_client":{"allow_local":true}}' WHERE id='w'`); e != nil {
		t.Fatal(e)
	}
	human := send(false)
	if human.Code != 200 || !strings.Contains(human.Body.String(), "stored-token") {
		t.Fatal(human.Code, human.Body.String())
	}
	if _, e = repo.SaveRequest(ctx, "w", "", apiclient.UpsertRequest{Name: "Known", Method: "GET", URL: url}); e != nil {
		t.Fatal(e)
	}
	request["confirm_new_host"] = false
	agent := send(true)
	if agent.Code != 200 || strings.Contains(agent.Body.String(), "stored-token") || strings.Contains(agent.Body.String(), "opaque-cookie") {
		t.Fatal("agent response not scrubbed", agent.Code, agent.Body.String())
	}
	reflectRequest := map[string]any{"url": "{{host}}", "headers": request["headers"], "environment_id": env.ID}
	raw, _ := json.Marshal(reflectRequest)
	w := call(f.handler, "POST", "/api/v1/workspaces/w/api-client/grpc/reflect", "", string(raw))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "privatefixture.Echo") || reflections.Load() != 2 {
		t.Fatal(w.Code, w.Body.String(), reflections.Load())
	}
	request["proto"] = ""
	w = send(false)
	if w.Code != 200 || reflections.Load() != 2 {
		t.Fatal("invoke ignored actual reflection cache", w.Code, w.Body.String(), reflections.Load())
	}
	request["method"] = "stored-token"
	w = send(false)
	if w.Code != 400 || strings.Contains(w.Body.String(), "stored-token") {
		t.Fatal("human engine error not scrubbed", w.Code, w.Body.String())
	}
	var history int
	if e = f.store.Reader.QueryRow(`SELECT count(*) FROM api_history`).Scan(&history); e != nil || history != 0 {
		t.Fatal("gRPC invented history writes", history, e)
	}

	request["method"] = "/privatefixture.Echo/Watch"
	w = send(true)
	if w.Code != 200 || strings.Contains(w.Body.String(), "stored-token") {
		t.Fatal("stream agent response differs", w.Code, w.Body.String())
	}
	var streamReply apiclient.Response
	if e = json.Unmarshal(w.Body.Bytes(), &streamReply); e != nil {
		t.Fatal(e)
	}
	var messages []any
	if e = json.Unmarshal([]byte(streamReply.Body), &messages); e != nil || len(messages) != 2 || streamReply.Status != 200 || streamReply.Truncated {
		t.Fatal("stream array/status lost", streamReply, e)
	}
	request["vars"] = map[string]any{"tenant": "fail"}
	w = send(true)
	if w.Code != 200 || strings.Contains(w.Body.String(), "stored-token") {
		t.Fatal("stream error response differs", w.Code, w.Body.String())
	}
	if e = json.Unmarshal(w.Body.Bytes(), &streamReply); e != nil || streamReply.Status != 500 || streamReply.StatusText != "gRPC PermissionDenied" || !strings.Contains(streamReply.Body, "terminal") {
		t.Fatal("stream terminal status lost", streamReply, e)
	}
	if calls.Load() != 5 {
		t.Fatal("unexpected real RPC count", calls.Load())
	}
	if reflections.Load() != 2 {
		t.Fatal("stream ignored reflection cache", reflections.Load())
	}
}
