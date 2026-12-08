package awshttp

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type originalHTTPDisconnect struct{ data *strings.Reader }

func (r *originalHTTPDisconnect) Read(b []byte) (int, error) {
	if r.data == nil {
		r.data = strings.NewReader(strings.Repeat("y", 64*1024))
	}
	n, e := r.data.Read(b)
	if e == io.EOF {
		return n, errors.New("client went away")
	}
	return n, e
}
func originalHTTPPut(t *testing.T, f *fixture, uri string, body io.Reader, length int64) (int, map[string]any) {
	t.Helper()
	r := httptest.NewRequest("PUT", "/api/v1"+uri, body)
	r.Header.Set("Content-Type", "text/plain")
	r.ContentLength = length
	r.Header.Set("Content-Length", stringNumber(length))
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	var v map[string]any
	d := json.NewDecoder(strings.NewReader(w.Body.String()))
	d.UseNumber()
	if e := d.Decode(&v); e != nil {
		t.Fatal(w.Code, w.Body.String(), e)
	}
	return w.Code, v
}
func stringNumber(n int64) string { return json.Number(fmt.Sprint(n)).String() }

// Normalize only flag spelling in this controlled fake-CLI log. No evaluation,
// synthetic log line, command invocation, or operation-name translation occurs.
func originalHTTPUploadCommand(line string) string {
	_, command, ok := strings.Cut(line, " ARGS=")
	if !ok {
		return ""
	}
	var normalized []string
	for _, argument := range strings.Fields(command) {
		if flag, value, equal := strings.Cut(argument, "="); equal && strings.HasPrefix(flag, "--") {
			normalized = append(normalized, flag, value)
		} else {
			normalized = append(normalized, argument)
		}
	}
	return strings.Join(normalized, " ")
}

// Original source: crates/otto-aws/tests/api.rs::s3_upload_streams_and_aborts_an_interrupted_multipart_upload; source case SHA256 eaa7849b01db5f2545be409d22667f1f464234760b90505cdc232aaaa5ef8298.
// Transport adaptation: normal Go uploads now own an exact multipart UploadId.
// Preserve the HTTP/body/cleanup predicates, but prove the actual new CLI sequence
// rather than fabricate source-era s3-cp log entries. The source had no transient
// spool; bounded Go console uploads use owned FIFO JSON with no payload file.
func TestOriginalAWSCase113(t *testing.T) {
	f := setup(t)
	ids := []string{}
	for _, profile := range []string{"upload-ok", "upload-cut"} {
		_, a := originalHTTPObject(t, f, "POST", "/aws/accounts", originalHTTPProfile(profile, profile))
		ids = append(ids, a["id"].(string))
	}
	payload := strings.Repeat("x", 200000)
	st, v := originalHTTPPut(t, f, "/aws/accounts/"+ids[0]+"/s3/buckets/logs-prod/object?key=up/small.txt&overwrite=true", strings.NewReader(payload), int64(len(payload)))

	// source-assert: 1
	if st != 201 {
		t.Fatal("stream upload created")
	}

	// source-assert: 2
	if v["size"] != json.Number("200000") {
		t.Fatal("stream upload size")
	}
	got, e := os.ReadFile(filepath.Join(f.dir, "upload.upload-ok"))
	if e != nil {
		t.Fatal(e)
	}

	// source-assert: 3
	if len(got) != 200000 {
		t.Fatal("whole stdin body")
	}
	if string(got) != payload {
		t.Fatal("multipart publication changed upload bytes")
	}
	entries, e := os.ReadDir(filepath.Join(f.dir, "tmp"))
	if e != nil && !os.IsNotExist(e) {
		t.Fatal(e)
	}

	// source-assert: 4
	if len(entries) != 0 {
		t.Fatal("no streamed upload spool")
	}
	ownedSpools, e := filepath.Glob(filepath.Join(f.dir, "s3-owned-upload-*"))
	if e != nil || len(ownedSpools) != 0 {
		t.Fatal("owned multipart spool retained after return", ownedSpools, e)
	}
	steps := []string{
		"s3api create-multipart-upload --bucket logs-prod --key up/small.txt --content-type text/plain --output json",
		"s3api upload-part --bucket logs-prod --key up/small.txt --upload-id u-1 --part-number 1 --content-length 200000 --cli-input-json file://",
		"s3api complete-multipart-upload --bucket logs-prod --key up/small.txt --upload-id u-1 --cli-input-json file://",
	}
	next := 0
	for _, l := range strings.Split(originalHTTPCalls(t, f), "\n") {
		if next == len(steps) || !strings.Contains(l, "PROFILE=upload-ok ") || !strings.Contains(originalHTTPUploadCommand(l), steps[next]) {
			continue
		}
		if next > 0 && !strings.Contains(originalHTTPUploadCommand(l), "--cli-binary-format base64 --output json") {
			continue
		}
		next++
	}
	matched := next == len(steps)

	// source-assert: 5
	if !matched {
		t.Fatal("streamed upload CLI argv")
	}
	st, _ = originalHTTPPut(t, f, "/aws/accounts/"+ids[1]+"/s3/buckets/logs-prod/object?key=up/big.bin&overwrite=true", &originalHTTPDisconnect{}, 10*1024*1024)

	// source-assert: 6
	if st < 400 || st >= 500 {
		t.Fatal("interrupted body client error")
	}
	aborted := false
	for i := 0; i < 100; i++ {
		for _, l := range strings.Split(originalHTTPCalls(t, f), "\n") {
			if strings.Contains(l, "PROFILE=upload-cut ") && strings.Contains(originalHTTPUploadCommand(l), "s3api abort-multipart-upload --bucket logs-prod --key up/big.bin --upload-id u-1 --output json") {
				aborted = true
			}
		}
		if aborted {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	// source-assert: 7
	if !aborted {
		t.Fatal("interrupted multipart cleanup")
	}

}
