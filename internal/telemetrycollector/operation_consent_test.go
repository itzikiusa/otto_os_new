package telemetrycollector

import (
	"context"
	"otto/internal/telemetry"
	"testing"
)

func TestClientSpanDoesNotOutliveItsConsent(t *testing.T) {
	ctx := context.Background()
	service := coreService(t)
	on := service.Config()
	on.Enabled = true
	if err := service.Configure(ctx, on); err != nil {
		t.Fatal(err)
	}
	scope := telemetry.Scope(ctx, service, telemetry.NewSpanRecord("http.post.mcp", "mcp", 0))
	finish := telemetry.StartClientSpan(scope, "mcp.sse.invoke")
	if finish == nil {
		t.Fatal("opted-in operation did not start")
	}
	if err := service.Configure(ctx, telemetry.DefaultConfig()); err != nil {
		t.Fatal(err)
	}
	if err := service.Configure(ctx, on); err != nil {
		t.Fatal(err)
	}
	finish("error")
	if n := service.Status().Queued; n != 0 {
		t.Fatalf("revoked in-flight operation was queued after re-enable: %d", n)
	}
	current := telemetry.Scope(ctx, service, telemetry.NewSpanRecord("http.post.mcp", "mcp", 0))
	next := telemetry.StartClientSpan(current, "mcp.sse.invoke")
	if next == nil {
		t.Fatal("newly opted-in operation did not start")
	}
	next("ok")
	if n := service.Status().Queued; n != 1 {
		t.Fatalf("new consent did not queue the new operation: %d", n)
	}
}
