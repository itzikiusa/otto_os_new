package apiclienthttp

import "strings"

func grpcRoute(path string) (wid, operation, pattern string) {
	tail, ok := strings.CutPrefix(path, "/api/v1/workspaces/")
	if !ok {
		return "", "", ""
	}
	parts := strings.Split(tail, "/")
	if len(parts) != 4 || parts[0] == "" || parts[1] != "api-client" || parts[2] != "grpc" {
		return "", "", ""
	}
	switch parts[3] {
	case "describe", "invoke", "reflect":
		return parts[0], parts[3], "/api/v1/workspaces/{wid}/api-client/grpc/" + parts[3]
	}
	return "", "", ""
}

// HandlesGRPC reports whether escaped path targets a workspace API Client gRPC
// endpoint. It stays untagged so disabled-edition builds still route these paths
// through auth/role enforcement into fail-closed 501 feature_disabled.
func HandlesGRPC(path string) bool { _, _, pattern := grpcRoute(path); return pattern != "" }
