//go:build unix

package sessionmanager

import (
	"context"
	"os"
	"otto/internal/core"
	"path/filepath"
	"testing"
)

func TestReviewMockupContextCannotAdoptUnboundReceiptAndManualDirectory(t *testing.T) {
	m, _, _, ws := fixture(t)
	ctx := context.Background()
	id := core.NewID()
	b := MockupRootBinding{WorkspaceID: ws.ID, StoryID: "story", AttachmentID: id}
	if e := m.recordStudioRoot(ctx, b.sharedBinding(), mockupStudioRoot); e != nil {
		t.Fatal(e)
	}
	cwd := filepath.Join(m.options.DataDir, "product", "mockup_assist", id)
	if e := os.MkdirAll(cwd, 0700); e != nil {
		t.Fatal(e)
	}
	sentinel := filepath.Join(cwd, "manual")
	if e := os.WriteFile(sentinel, []byte("untouched"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, release, e := m.MockupRootContext(ctx, b, cwd); e == nil {
		release()
		t.Fatal("MockupRootContext adopted unbound receipt plus manual directory; only exclusive bound Mockup mint may authorize scratch")
	}
	body, e := os.ReadFile(sentinel)
	if e != nil || string(body) != "untouched" {
		t.Fatal("manual data changed", e)
	}
}
