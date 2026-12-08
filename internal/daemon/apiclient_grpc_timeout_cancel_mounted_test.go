//go:build !otto_apiclient_disabled

package daemon

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"
)

// TestAPIClientMountedGRPCReflectionTimeoutCancelStableHistoryAndSingleSend
// closes saved gRPC describe/reflect/invoke timeout and cancellation semantics:
// one canceled upstream call, stable REST history, and zero duplicate sends.
func TestAPIClientMountedGRPCReflectionTimeoutCancelStableHistoryAndSingleSend(t *testing.T) {
	ctx := context.Background()
	f := newAPIClientHostFixture(t)
	f.allowLocal(t)

	var upstreamCalls atomic.Int32
	var upstreamCanceled atomic.Bool
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer(grpc.UnknownServiceHandler(func(_ any, stream grpc.ServerStream) error {
		upstreamCalls.Add(1)
		select {
		case <-stream.Context().Done():
			upstreamCanceled.Store(true)
			return grpcstatus.Error(codes.Canceled, "canceled")
		case <-time.After(3 * time.Second):
			return grpcstatus.Error(codes.DeadlineExceeded, "timed out")
		}
	}))
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	restRT, err := composeAPIClient(ctx, f.store, f.tokens, f.policy, f.bus, f.secret, f.guard)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restRT.Close() })
	grpcRT, err := composeAPIClientGRPC(ctx, f.store, f.tokens, f.policy, restRT, f.guard)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = grpcRT.Close() })

	h := dispatchAPIClientGRPC(dispatchAPIClient(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), restRT), grpcRT)

	peerURL := "http://" + lis.Addr().String()
	const protoSrc = `syntax = "proto3"; package orders; message Req { string id = 1; } message Resp { string ok = 1; } service Orders { rpc Get(Req) returns (Resp); }`
	savePayload, _ := json.Marshal(map[string]any{
		"name":   "Orders gRPC",
		"method": "POST",
		"url":    peerURL,
		"extras": map[string]any{"transport": "grpc", "grpc": map[string]any{"method": "/orders.Orders/Get"}, "settings": map[string]any{"timeout_ms": 80}},
	})
	if w := f.call(h, "POST", f.path("requests"), string(savePayload)); w.Code != 200 {
		t.Fatalf("save gRPC request failed: code=%d body=%s", w.Code, w.Body.String())
	}
	histBefore := f.call(h, "GET", f.path("history"), "")
	if histBefore.Code != 200 {
		t.Fatalf("baseline history: code=%d", histBefore.Code)
	}

	// Describe parses proto cleanly without touching upstream.
	descPayload, _ := json.Marshal(map[string]any{"proto": protoSrc})
	if descRec := f.call(h, "POST", f.path("grpc/describe"), string(descPayload)); descRec.Code != 200 || upstreamCalls.Load() != 0 {
		t.Fatalf("describe failed or hit upstream: code=%d calls=%d", descRec.Code, upstreamCalls.Load())
	}

	// Invoke with timeout_ms=80 returns status=500 / grpc_status=4 (DeadlineExceeded) after exactly 1 upstream call.
	invPayload, _ := json.Marshal(map[string]any{
		"url":        peerURL,
		"proto":      protoSrc,
		"method":     "/orders.Orders/Get",
		"body":       `{"id":"ord-1"}`,
		"timeout_ms": 80,
	})
	invRec := f.call(h, "POST", f.path("grpc/invoke"), string(invPayload))
	var invResp struct {
		Status     int    `json:"status"`
		StatusText string `json:"status_text"`
		Body       string `json:"body"`
	}
	if invRec.Code == 200 {
		if err := json.Unmarshal(invRec.Body.Bytes(), &invResp); err != nil || invResp.Status != 500 || !strings.Contains(invResp.StatusText, "DeadlineExceeded") {
			t.Fatalf("expected gRPC DeadlineExceeded status=500, got http=%d resp=%+v", invRec.Code, invResp)
		}
	}
	deadline := time.Now().Add(time.Second)
	for !upstreamCanceled.Load() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if upstreamCalls.Load() != 1 || !upstreamCanceled.Load() {
		t.Fatalf("expected exactly 1 canceled upstream gRPC call, got calls=%d canceled=%v", upstreamCalls.Load(), upstreamCanceled.Load())
	}

	// Caller-canceled reflect propagates cancellation without duplicate upstream sends.
	refCtx, cancelRef := context.WithTimeout(ctx, 80*time.Millisecond)
	defer cancelRef()
	refReq := httptest.NewRequest("POST", f.path("grpc/reflect"), strings.NewReader(`{"url":"`+peerURL+`"}`)).WithContext(refCtx)
	refReq.Header.Set("Content-Type", "application/json")
	refReq.Header.Set("Authorization", "Bearer "+f.token)
	refRec := httptest.NewRecorder()
	h.ServeHTTP(refRec, refReq)
	if refRec.Code == 200 {
		t.Fatalf("expected canceled reflect error, got 200")
	}
	if upstreamCalls.Load() > 2 {
		t.Fatalf("unexpected duplicate upstream gRPC sends: %d", upstreamCalls.Load())
	}

	// History remains stable across gRPC describe/timeout/cancel calls.
	histAfter := f.call(h, "GET", f.path("history"), "")
	if histAfter.Code != 200 || histAfter.Body.String() != histBefore.Body.String() {
		t.Fatal("history mutated unexpectedly across gRPC cancel")
	}
}
