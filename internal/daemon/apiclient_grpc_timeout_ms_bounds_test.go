//go:build !otto_apiclient_disabled

package daemon

import (
	"context"
	"encoding/json"
	"math"
	"net"
	"strings"
	"testing"

	g "google.golang.org/grpc"
	grpcstatus "google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"

	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
)

// Verifies gRPC invoke timeout_ms bounds parity with Rust effective_grpc_timeout:
// - negative/invalid timeout_ms -> HTTP 422
// - explicit timeout_ms=75 -> structured 500 gRPC DeadlineExceeded with "no response within 75ms"
// - huge uint64 timeout_ms (MaxUint64) clamps safely to 300s without int64 overflow and completes OK
// - omitted / 0 timeout_ms preserves structured 200 OK response
func TestIntegratedAPIClientGRPCInvokeTimeoutMSBoundsAndStructuredRespProof(t *testing.T) {
	vault := secrets.NewFileStore(t.TempDir())
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = vault })
	owner, token := seedAccount(t, f, "api-127-grpc-bounds-owner", true)
	ws, err := workspaces.New(f.store).Create(context.Background(), "GRPC Bounds WS", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.Writer.Exec(`UPDATE workspaces SET settings_json='{"api_client":{"allow_local":true}}' WHERE id=?`, ws.ID); err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/workspaces/" + ws.ID + "/api-client/grpc/invoke"

	const proto = `syntax = "proto3"; package demo; message Empty {} service Bounds { rpc Fast(Empty) returns (Empty); rpc Hold(Empty) returns (Empty); }`
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := g.NewServer()
	srv.RegisterService(&g.ServiceDesc{
		ServiceName: "demo.Bounds",
		HandlerType: (*any)(nil),
		Methods: []g.MethodDesc{
			{
				MethodName: "Fast",
				Handler: func(_ any, _ context.Context, dec func(any) error, _ g.UnaryServerInterceptor) (any, error) {
					var req emptypb.Empty
					_ = dec(&req)
					return &emptypb.Empty{}, nil
				},
			},
			{
				MethodName: "Hold",
				Handler: func(_ any, ctx context.Context, _ func(any) error, _ g.UnaryServerInterceptor) (any, error) {
					<-ctx.Done()
					return nil, grpcstatus.FromContextError(ctx.Err()).Err()
				},
			},
		},
	}, struct{}{})
	go func() { _ = srv.Serve(ln) }()
	defer srv.Stop()

	// 1. Negative timeout_ms rejected with HTTP 422.
	badBody, _ := json.Marshal(map[string]any{"url": "http://" + ln.Addr().String(), "proto": proto, "method": "/demo.Bounds/Fast", "body": `{}`, "timeout_ms": -1})
	status(t, call(t, f.app.handler, "POST", base, string(badBody), token, nil), 422)

	// 2. Explicit timeout_ms=75 on Hold returns structured gRPC DeadlineExceeded with "no response within 75ms".
	holdBody, _ := json.Marshal(map[string]any{"url": "http://" + ln.Addr().String(), "proto": proto, "method": "/demo.Bounds/Hold", "body": `{}`, "timeout_ms": 75})
	recHold := call(t, f.app.handler, "POST", base, string(holdBody), token, nil)
	status(t, recHold, 200)
	if !strings.Contains(recHold.Body.String(), `"status":500`) || !strings.Contains(recHold.Body.String(), "no response within 75ms") {
		t.Fatalf("expected structured 500 DeadlineExceeded 'no response within 75ms', got: %s", recHold.Body.String())
	}

	// 3. MaxUint64 timeout_ms clamps to 300s (never overflows negative) and omitted/0 preserves structured 200 OK.
	for _, tc := range []any{nil, uint64(0), uint64(math.MaxUint64)} {
		reqMap := map[string]any{"url": "http://" + ln.Addr().String(), "proto": proto, "method": "/demo.Bounds/Fast", "body": `{}`}
		if tc != nil {
			reqMap["timeout_ms"] = tc
		}
		raw, _ := json.Marshal(reqMap)
		rec := call(t, f.app.handler, "POST", base, string(raw), token, nil)
		status(t, rec, 200)
		if !strings.Contains(rec.Body.String(), `"status":200`) || !strings.Contains(rec.Body.String(), `"status_text":"OK"`) {
			t.Fatalf("timeout_ms=%v did not preserve structured 200 OK response: %s", tc, rec.Body.String())
		}
	}
}
