package daemon

import (
	"context"
	"otto/internal/plugins/httpapi"
	"testing"
)

func TestPluginCodexOwnedCompositionRejectsTypedNilWithoutLaunch(t *testing.T) {
	var runner *httpapi.HeadlessAgents
	actual, err := ownPluginCodex(context.Background(), runner)
	if err == nil || actual != nil {
		t.Fatal("typed nil configuration was adopted", actual, err)
	}
}
