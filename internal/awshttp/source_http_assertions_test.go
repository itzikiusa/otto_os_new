package awshttp

import "testing"

// Original crates/otto-aws/src/http.rs attachment_name_is_last_segment_and_sanitized.
func TestOriginalAWSCase040(t *testing.T) {
	// source-assert: 1
	if attachmentName("logs/2024/app.log") != "app.log" {
		t.Fatal("last segment")
	}
	// source-assert: 2
	if attachmentName("weird\"name\n.txt") != "weirdname.txt" {
		t.Fatal("header sanitizer")
	}
	// source-assert: 3
	if attachmentName("dir/") != "dir" {
		t.Fatal("trailing separator")
	}
	// source-assert: 4
	if attachmentName("\"\"") != "download" {
		t.Fatal("empty sanitized fallback")
	}
}
func TestOriginalAWSCase041(t *testing.T) {
	// source-assert: 1
	if len(commercialRegions) < 30 {
		t.Fatal("static region list too short")
	}
	found := false
	codes := map[string]bool{}
	for _, r := range commercialRegions {
		if r.Code == "eu-west-1" {
			found = true
		}
		codes[r.Code] = true
	}
	// source-assert: 2
	if !found {
		t.Fatal("eu-west-1 missing")
	}
	// source-assert: 3
	if len(codes) != len(commercialRegions) {
		t.Fatal("duplicate region code")
	}
}
