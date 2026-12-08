package nativebridge

import (
	"os"
	"strings"
	"testing"
)

// This pinned-fork maintenance contract checks a structural guarantee that a
// lucky run-loop scheduling result cannot establish. The real fixture separately
// checks bridge availability at the first page script, before awaiting ready.
func TestPinnedWailsNativeHookPrecedesInitialNavigation(t *testing.T) {
	source, err := os.ReadFile("../../../third_party/wails-v3.0.0/pkg/application/webview_window_darwin.go")
	if err != nil {
		t.Fatal(err)
	}
	hook := strings.Index(string(source), "w.prepareNativeReady()")
	navigate := strings.Index(string(source), "startURL, err := assetserver.GetStartURL(options.URL)")
	if hook < 0 || navigate < 0 || hook > navigate {
		t.Fatal("native-ready hook runs after initial navigation; document-start bootstrap ordering is not guaranteed")
	}
}
