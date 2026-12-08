package apiclienthttp

import (
	"context"
	"os"
	"strings"
	"time"

	"otto/internal/apiclient"
)

// NewToggledOpenAPIExporter gates optional OpenAPI worker execution strictly behind
// an explicit opt-in toggle (`enabled` or OTTO_API_OPENAPI_WORKER=1). When disabled
// or when versionDir is empty/missing, it returns nil so apiclienthttp executes
// native apiclient.CollectionToOpenAPI directly with instant rollback.
func NewToggledOpenAPIExporter(enabled bool, versionDir string, timeout time.Duration) func(context.Context, apiclient.Collection, []apiclient.Request) (map[string]any, error) {
	if !enabled {
		return nil
	}
	dir := strings.TrimSpace(versionDir)
	if dir == "" {
		return nil
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return nil
	}
	return NewValidatedPackageOpenAPIExporter(dir, timeout)
}
