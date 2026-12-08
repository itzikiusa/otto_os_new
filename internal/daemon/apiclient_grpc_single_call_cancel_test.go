//go:build !otto_apiclient_disabled

package daemon

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"sync/atomic"
	"testing"

	g "google.golang.org/grpc"
	grpcstatus "google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"

	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
)

// Verifies mounted gRPC fixture with BOTH default (omitted) and explicit timeout_ms
// delivers exactly one RPC call per invoke (no hidden retry) and returns controlled
// DeadlineExceeded/Canceled status when stalled past explicit timeout_ms.
func TestIntegratedAPIClientGRPCDefaultAndExplicitTimeoutSingleCallOrCanceledProof(t *testing.T) {
	vault := secrets.NewFileStore(t.TempDir())
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = vault })
	owner, token := seedAccount(t, f, "api-129-grpc-single-owner", true)
	ws, err := workspaces.New(f.store).Create(context.Background(), "GRPC Single Call WS", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.Writer.Exec(`UPDATE workspaces SET settings_json='{"api_client":{"allow_local":true}}' WHERE id=?`, ws.ID); err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/workspaces/" + ws.ID + "/api-client/grpc/invoke"

	const proto = `syntax = "proto3"; package demo; message Empty {} service Once { rpc Echo(Empty) returns (Empty); rpc Stall(Empty) returns (Empty); }`
	var echoCalls, stallCalls atomic.Int32
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := g.NewServer()
	srv.RegisterService(&g.ServiceDesc{
		ServiceName: "demo.Once",
		HandlerType: (*any)(nil),
		Methods: []g.MethodDesc{
			{
				MethodName: "Echo",
				Handler: func(_ any, _ context.Context, dec func(any) error, _ g.UnaryServerInterceptor) (any, error) {
					echoCalls.Add(1)
					var req emptypb.Empty
					_ = dec(&req)
					return &emptypb.Empty{}, nil
				},
			},
			{
				MethodName: "Stall",
				Handler: func(_ any, ctx context.Context, _ func(any) error, _ g.UnaryServerInterceptor) (any, error) {
					stallCalls.Add(1)
					<-ctx.Done()
					return nil, grpcstatus.FromContextError(ctx.Err()).Err()
				},
			},
		},
	}, struct{}{})
	go func() { _ = srv.Serve(ln) }()
	defer srv.Stop()

	// 1. Default timeout (omitted) invokes Echo exactly once.
	defBody, _ := json.Marshal(map[string]any{"url": "http://" + ln.Addr().String(), "proto": proto, "method": "/demo.Once/Echo", "body": `{}`})
	recDef := call(t, f.app.handler, "POST", base, string(defBody), token, nil)
	status(t, recDef, 200)
	if echoCalls.Load() != 1 || !strings.Contains(recDef.Body.String(), `"status":200`) {
		t.Fatalf("default gRPC invoke calls=%d body=%s", echoCalls.Load(), recDef.Body.String())
	}

	// 2. Explicit short timeout_ms=80 invokes Stall exactly once and returns controlled DeadlineExceeded/Canceled.
	expBody, _ := json.Marshal(map[string]any{"url": "http://" + ln.Addr().String(), "proto": proto, "method": "/demo.Once/Stall", "body": `{}`, "timeout_ms": 80})
	recExp := call(t, f.app.handler, "POST", base, string(expBody), token, nil)
	status(t, recExp, 200)
	if stallCalls.Load() != 1 || (!strings.Contains(recExp.Body.String(), "DeadlineExceeded") && !strings.Contains(recExp.Body.String(), "Cancelled")) {
		t.Fatalf("explicit gRPC timeout calls=%d body=%s", stallCalls.Load(), recExp.Body.String())
	}
}
