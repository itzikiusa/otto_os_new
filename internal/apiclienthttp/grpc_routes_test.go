package apiclienthttp

import "testing"

func TestHandlesGRPCRouteMatcherUntagged(t *testing.T) {
	for _, valid := range []string{
		"/api/v1/workspaces/ws-1/api-client/grpc/describe",
		"/api/v1/workspaces/ws-1/api-client/grpc/reflect",
		"/api/v1/workspaces/ws-1/api-client/grpc/invoke",
	} {
		if !HandlesGRPC(valid) {
			t.Fatalf("expected HandlesGRPC(%q) = true", valid)
		}
	}
	for _, invalid := range []string{
		"/api/v1/workspaces/ws-1/api-client/grpc",
		"/api/v1/workspaces/ws-1/api-client/grpc/unknown",
		"/api/v1/workspaces/ws-1/api-client/grpc/invoke/",
		"/api/v1/workspaces/ws-1/api-client/grpc/invoke/extra",
		"/api/v1/workspaces//api-client/grpc/invoke",
		"/api/v1/workspaces/ws-1/api-client/collections",
	} {
		if HandlesGRPC(invalid) {
			t.Fatalf("expected HandlesGRPC(%q) = false", invalid)
		}
	}
}
