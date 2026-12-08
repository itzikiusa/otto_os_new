package awshttp

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAWSHTTPAthenaWorkgroupDetailExistingAuthAndResult(t *testing.T) {
	f := setup(t)
	id := f.create(t)
	workgroups := "/aws/accounts/" + id + "/athena/workgroups/"
	bin := filepath.Join(f.dir, "aws")
	script := `#!/bin/sh
case "$1 $2 $3 $4" in
 "athena get-work-group --work-group primary") printf '%s\n' '{"WorkGroup":{"State":"DISABLED","Configuration":{"ResultConfiguration":{"OutputLocation":"s3://fixture/athena/"}}}}';;
 *) exit 97;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	f.actor = &f.user
	denied := f.call(http.MethodGet, workgroups+"primary", "")
	if denied.Code != http.StatusForbidden {
		t.Fatalf("excluded actor reached ordinary Athena detail: %d %s", denied.Code, denied.Body.String())
	}
	f.actor = &f.root
	invalid := f.call(http.MethodGet, workgroups+"invalid%20group", "")
	if invalid.Code != http.StatusBadRequest || !strings.Contains(invalid.Body.String(), "invalid workgroup") {
		t.Fatalf("registered leaf did not validate the workgroup: %d %s", invalid.Code, invalid.Body.String())
	}
	allowed := f.call(http.MethodGet, workgroups+"primary?region=eu-west-1", "")
	if allowed.Code != http.StatusOK ||
		strings.TrimSpace(allowed.Body.String()) != `{"name":"primary","state":"DISABLED","output_location":"s3://fixture/athena/","details_loaded":true}` {
		t.Fatalf("saved workgroup detail %d %s", allowed.Code, allowed.Body.String())
	}
}
