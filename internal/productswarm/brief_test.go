package productswarm

import (
	"otto/internal/productrepo"
	"strings"
	"testing"
)

// The seven predicates from source swarm.rs's fifth discovery-family case.
func TestSourceBriefIncludesDiscoveryFramingAndAbsoluteAttachmentPaths(t *testing.T) {
	a := productrepo.ProductAttachment{ID: "a1", StoryID: "s1", WorkspaceID: "w1", Filename: "mock.png", Mime: "image/png", SizeBytes: 10, StoragePath: "product/attachments/s1/a1.png", Kind: "image", Source: "user", CreatedBy: "u1"}
	if !strings.Contains(DiscoveryMissionFraming, "DISCOVERY") {
		t.Fatal("discovery framing")
	}
	if !strings.Contains(DiscoveryMissionFraming, "Do NOT write production code") {
		t.Fatal("implementation forbidden")
	}
	section := RenderAttachmentsSection("/var/otto-data", []productrepo.ProductAttachment{a})
	if !strings.Contains(section, "## Attachments") {
		t.Fatal(section)
	}
	if !strings.Contains(section, "Open these with your file tools") {
		t.Fatal(section)
	}
	if !strings.Contains(section, "/var/otto-data/product/attachments/s1/a1.png") {
		t.Fatal(section)
	}
	if !strings.Contains(section, "- mock.png (image/png) — /") {
		t.Fatal(section)
	}
	if RenderAttachmentsSection("/var/otto-data", nil) != "" {
		t.Fatal("empty header")
	}
}
func TestDiscoveryAttachmentPathsRetainSourceRawJoinAndAbsoluteOverride(t *testing.T) {
	atts := []productrepo.ProductAttachment{{Filename: "outside", StoragePath: "/source/absolute"}, {Filename: "alias", StoragePath: "child/../file"}}
	s := RenderAttachmentsSection("/captured/link/..", atts)
	if !strings.Contains(s, "/source/absolute") || !strings.Contains(s, "/captured/link/../child/../file") {
		t.Fatal(s)
	}
}
