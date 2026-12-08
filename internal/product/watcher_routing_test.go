package product

import (
	"flag"
	"os"
	"strings"
	"testing"
)

var watcherSourceOracle = flag.String("otto-product-watcher-source", "", "explicit compiled source path for unpublished overlay verification; physical tests default to watcher_poll.go")

func TestSourceWatcherReconcileUsesUntrustedRunner(t *testing.T) {
	// go test runs from the package directory even with trimmed source paths.
	// An unpublished overlay must still supply its exact source explicitly.
	path := "watcher_poll.go"
	if *watcherSourceOracle != "" {
		path = *watcherSourceOracle
	}
	raw, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(path, e)
	}
	if !strings.Contains(string(raw), ".RunAgentUntrusted(") {
		t.Fatal("watcher must use genuine untrusted runner")
	}
	if strings.Contains(string(raw), ".RunAgent(") {
		t.Fatal("watcher must never use full-tool runner")
	}
}
