package designhall

import (
	"strings"
	"testing"
)

func TestReviewImportMissingAttachmentRetainsSourceErrorWithoutPrivatePath(t *testing.T) {
	svc, _ := privateService(t)
	_, e := svc.readImportAttachment("product/attachments/missing.html")
	if e == nil {
		t.Fatal("missing file accepted")
	}
	if e.Error() != "file unavailable: No such file or directory (os error 2)" {
		t.Fatalf("sourceIO error changed: %q; privateRootExposed=%v", e.Error(), strings.Contains(e.Error(), svc.DataDir()))
	}
}
