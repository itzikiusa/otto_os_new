//go:build !otto_apiclient_disabled

package daemon

import (
	"context"
	"encoding/json"
	g "google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/reflection"
	"net"
	"otto/internal/access"
	"otto/internal/apiclient"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
	"strings"
	"sync/atomic"
	"testing"
)

const mountedHealthProto = `syntax="proto3";package grpc.health.v1;service Health{rpc Check(HealthCheckRequest)returns(HealthCheckResponse);}message HealthCheckRequest{string service=1;}message HealthCheckResponse{enum ServingStatus{UNKNOWN=0;SERVING=1;NOT_SERVING=2;SERVICE_UNKNOWN=3;}ServingStatus status=1;}`

func TestIntegratedAPIClientGRPCMountedSourceAuthentication(t *testing.T) {
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = secrets.NewFileStore(t.TempDir()) })
	for _, operation := range []string{"describe", "reflect", "invoke"} {
		t.Run(operation, func(t *testing.T) {
			status(t, call(t, f.app.handler, "POST", "/api/v1/workspaces/private/api-client/grpc/"+operation, "", "", nil), 401)
		})
	}
}
func TestIntegratedAPIClientGRPCActualEditorSecretEnvironmentAndPrivateHTTP2(t *testing.T) {
	secretStore := secrets.NewFileStore(t.TempDir())
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = secretStore })
	owner, ownerToken := seedAccount(t, f, "grpc-mount-owner", true)
	editor, token := seedAccount(t, f, "grpc-mount-editor", false)
	ws, e := workspaces.New(f.store).Create(context.Background(), "Private gRPC mount", t.TempDir(), owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	if e = workspaces.New(f.store).SetMember(context.Background(), ws.ID, editor.ID, workspaces.Editor); e != nil {
		t.Fatal(e)
	}
	if e = f.app.grants.SetGrants(context.Background(), editor.ID, []access.Grant{{Feature: access.ApiClient, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	// Actual ADMIN workspace opt-in, separate from untrusted gRPC request fields.
	status(t, call(t, f.app.handler, "PATCH", "/api/v1/workspaces/"+ws.ID, `{"settings":{"api_client":{"allow_local":true}}}`, ownerToken, nil), 200)
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	expected := new(atomic.Value)
	expected.Store("mounted-grpc-secret-v1")
	calls := new(atomic.Int32)
	reflections := new(atomic.Int32)
	check := func(ctx context.Context) {
		md, _ := metadata.FromIncomingContext(ctx)
		if got := md.Get("authorization"); len(got) != 1 || got[0] != "Bearer "+expected.Load().(string) {
			t.Error("mounted shared environment secret differs", md)
		}
	}
	server := g.NewServer(g.UnaryInterceptor(func(ctx context.Context, req any, info *g.UnaryServerInfo, next g.UnaryHandler) (any, error) {
		calls.Add(1)
		check(ctx)
		return next(ctx, req)
	}), g.StreamInterceptor(func(s any, stream g.ServerStream, info *g.StreamServerInfo, next g.StreamHandler) error {
		reflections.Add(1)
		check(stream.Context())
		return next(s, stream)
	}))
	healthService := health.NewServer()
	healthService.SetServingStatus("fixture-service", healthpb.HealthCheckResponse_SERVING)
	healthpb.RegisterHealthServer(server, healthService)
	reflection.Register(server)
	stopped := make(chan struct{})
	go func() { defer close(stopped); _ = server.Serve(listener) }()
	t.Cleanup(func() { server.Stop(); listener.Close(); <-stopped })
	url := "http://" + listener.Addr().String()
	base := "/api/v1/workspaces/" + ws.ID + "/api-client/"
	// Establish source host binding through the actual mounted REST repository.
	saved, _ := json.Marshal(map[string]any{"name": "Private gRPC target", "method": "GET", "url": url, "auth": map[string]any{"type": "none"}})
	status(t, call(t, f.app.handler, "POST", base+"requests", string(saved), token, nil), 200)
	variables := map[string]any{"host": url, "tenant": "default-service"}
	envInput := map[string]any{"name": "Private environment", "variables": variables, "secret_keys": []string{"token"}, "secret_values": map[string]string{"token": expected.Load().(string)}}
	raw, _ := json.Marshal(envInput)
	w := call(t, f.app.handler, "POST", base+"environments", string(raw), token, nil)
	status(t, w, 200)
	var environment apiclient.Environment
	if e = json.Unmarshal(w.Body.Bytes(), &environment); e != nil || environment.ID == "" {
		t.Fatal(environment, e)
	}
	describe, _ := json.Marshal(map[string]any{"proto": mountedHealthProto})
	w = call(t, f.app.handler, "POST", base+"grpc/describe", string(describe), token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), "grpc.health.v1.Health") {
		t.Fatal(w.Body.String())
	}
	headers := []map[string]string{{"key": "authorization", "value": "Bearer {{token}}"}}
	reflectBody, _ := json.Marshal(map[string]any{"url": "{{host}}", "headers": headers, "environment_id": environment.ID})
	w = call(t, f.app.handler, "POST", base+"grpc/reflect", string(reflectBody), token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), "grpc.health.v1.Health") || reflections.Load() != 2 {
		t.Fatal(w.Body.String(), reflections.Load())
	}
	invoke := map[string]any{"url": "{{host}}", "method": "/grpc.health.v1.Health/Check", "body": `{"service":"{{tenant}}"}`, "headers": headers, "environment_id": environment.ID, "vars": map[string]any{"tenant": "fixture-service"}}
	run := func() {
		t.Helper()
		body, _ := json.Marshal(invoke)
		reply := call(t, f.app.handler, "POST", base+"grpc/invoke", string(body), token, nil)
		status(t, reply, 200)
		var result apiclient.Response
		if e := json.Unmarshal(reply.Body.Bytes(), &result); e != nil || result.Status != 200 || !strings.Contains(result.Body, "SERVING") || result.ContentType == nil || *result.ContentType != "application/grpc+json" {
			t.Fatal(result, e)
		}
	}
	run()
	// Rotate through the same REST environment/SecretStore, then resolve again;
	// a duplicated or stale gRPC credential cache would fail the private peer.
	expected.Store("mounted-grpc-secret-v2")
	envInput["secret_values"] = map[string]string{"token": expected.Load().(string)}
	raw, _ = json.Marshal(envInput)
	status(t, call(t, f.app.handler, "PATCH", base+"environments/"+environment.ID, string(raw), token, nil), 200)
	run()
	// Source reflected-descriptor identity includes metadata: rotating the
	// actual credential must fetch a new authenticated descriptor pool.
	if calls.Load() != 2 || reflections.Load() != 4 {
		t.Fatal("private RPC/reflection cache counts differ", calls.Load(), reflections.Load())
	}
	var history int
	if e = f.store.Reader.QueryRow(`SELECT count(*) FROM api_history`).Scan(&history); e != nil || history != 0 {
		t.Fatal("gRPC invented REST history", history, e)
	}
	if f.app.apiClient.executor.State() != f.store {
		t.Fatal("REST executor/store identity differs")
	}
}
