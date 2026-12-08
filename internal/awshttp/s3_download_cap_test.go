package awshttp

import (
	"net/http"
	"strings"
	"testing"
)

func TestAWSHTTPS3DownloadAppliesCallerCapBeforeCopy(t *testing.T) {
	f := setup(t)
	id := f.create(t)
	grantUser(t, f, "aws", "aws_s3")
	children := []string{"bucket:logs-prod"}
	resourceUser(t, f, id, []string{"discover", "s3_read"}, &children)
	f.actor = &f.user

	path := "/aws/accounts/" + id + "/s3/buckets/logs-prod/download?key=logs/app.log"
	before := originalHTTPCalls(t, f)
	response := f.call(http.MethodGet, path+"&max_bytes=4", "")
	if response.Code != http.StatusRequestEntityTooLarge || !strings.Contains(response.Body.String(), "payload_too_large") {
		t.Fatalf("expected typed 413 for 11-byte object with a four-byte cap, got %d: %s", response.Code, response.Body.String())
	}
	calls := strings.TrimPrefix(originalHTTPCalls(t, f), before)
	if strings.Count(calls, "ARGS=s3api head-object ") != 1 || strings.Contains(calls, "ARGS=s3 cp ") {
		t.Fatalf("oversized object must issue only the S3 metadata request, got %s", calls)
	}

	// Equality permits the attachment, and inline preview applies its own cap.
	for _, query := range []string{"&max_bytes=11", "&inline=true&max_bytes=4"} {
		response := f.call(http.MethodGet, path+query, "")
		if response.Code != http.StatusOK || response.Body.String() != "hello world" {
			t.Fatalf("download %s got %d: %s", query, response.Code, response.Body.String())
		}
	}
}
