package daemon

import (
	"otto/internal/plugins/httpapi"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

func TestIndependentApplicationPluginDefaultBorrowsExistingOrchestrator(t *testing.T) {
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.pluginHostAPI = o.apiOrigin + "/api/v1/plugin-host"
		o.PluginsHome = filepath.Join(t.TempDir(), "owned-plugin-home")
		o.PluginAgents = nil
	})
	if f.app.plugins == nil || f.app.pluginHTTP == nil || f.app.database == nil || f.app.database.orchestrator == nil {
		t.Fatal("actual application did not compose plugin and shared Orchestrator owners")
	}
	if !httpapi.UsesOrchestrator(f.app.pluginHTTP, f.app.database.orchestrator.orchestrator) {
		t.Fatal("default actual plugin HTTP host does not borrow the application's existing Orchestrator")
	}
}
