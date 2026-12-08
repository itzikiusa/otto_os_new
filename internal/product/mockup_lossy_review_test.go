package product

import (
	"otto/internal/rustutf8"
	"testing"
)

func TestReviewMockupAgentCWDUsesSourceLossyStringWhileLiveFileRetainsRawPath(t *testing.T) {
	raw := "/private/mockup-\xff"
	file := raw + "/design.html"
	target := &mockupTurn{dir: raw, file: file}
	turn := target.Turn("private source control")
	if turn.Request.CWD != rustutf8.Lossy([]byte(raw)) {
		t.Fatalf("source dir.to_string_lossy() CWD differs: actual=%q expected=%q", turn.Request.CWD, rustutf8.Lossy([]byte(raw)))
	}
	live := target.Live()
	if live.Path == nil || *live.Path != file {
		t.Fatal("raw filesystem path was lossy converted")
	}
}
