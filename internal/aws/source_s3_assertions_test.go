package aws

import (
	"context"
	"io"
	"os"
	"os/exec"
	"otto/internal/chronotime"
	"reflect"
	"strings"
	"testing"
)

// Original source: crates/otto-aws/src/s3.rs::download_stream_stops_at_the_cap; source case SHA256 a2755b8ee955d19e744f60ffd42174a85e2ff986baf90b2a7692037d808f1802.
func TestOriginalAWSCase071(t *testing.T) {
	cmd := exec.Command("/bin/sh", "-c", "head -c 300000 /dev/zero")
	stdout, e := cmd.StdoutPipe()
	if e != nil {
		t.Fatal(e)
	}
	if e = cmd.Start(); e != nil {
		t.Fatal(e)
	}
	body := newCappedChildBody(cmd, stdout, 100000, func() {})
	data, readErr := io.ReadAll(body)
	_ = body.Close()

	// source-assert: 1
	if len(data) > 100000 {
		t.Fatal("stream exceeded cap")
	}

	// source-assert: 2
	if readErr == nil {
		t.Fatal("cap did not end with error")
	}
	cmd = exec.Command("/bin/sh", "-c", "head -c 300000 /dev/zero")
	stdout, e = cmd.StdoutPipe()
	if e != nil {
		t.Fatal(e)
	}
	if e = cmd.Start(); e != nil {
		t.Fatal(e)
	}
	body = newCappedChildBody(cmd, stdout, 300000, func() {})
	data, readErr = io.ReadAll(body)
	_ = body.Close()

	// source-assert: 3
	if readErr != nil {
		t.Fatal("uncapped-size stream failed")
	}

	// source-assert: 4
	if len(data) != 300000 {
		t.Fatal("complete stream byte count")
	}

}

// Original source: crates/otto-aws/src/s3.rs::ranged_meta_total_size; source case SHA256 808ddef0e2005f5ae54791b21f2f8fae3196ad0bd5497e41863dabee0a219c8e.
func TestOriginalAWSCase072(t *testing.T) {
	s, root, _, _ := serviceFixture(t)
	ctx := context.Background()
	a, e := s.Create(ctx, root.ID, UpsertAccountRequest{Name: ptr("fixture"), AuthMode: ptr(AccessKeys), AccessKeyID: ptr("A"), SecretAccessKey: ptr("private")})
	if e != nil {
		t.Fatal(e)
	}
	row, e := s.Repo.Get(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	bin, _ := s.binary()
	writeCLI := func(meta string) {
		t.Helper()
		if e := os.WriteFile(bin, []byte("#!/bin/sh\nprintf x > \"$9\"\nprintf '"+meta+"'\n"), 0700); e != nil {
			t.Fatal(e)
		}
	}
	writeCLI(`{"ContentType":"text/plain","ContentLength":100,"ContentRange":"bytes 0-99/12345"}`)
	_, m, e := s.rangedS3(ctx, row, "bucket", "k", 100, nil)
	if e != nil {
		t.Fatal(e)
	}

	// source-assert: 1
	if m.TotalSize() == nil || *m.TotalSize() != 12345 {
		t.Fatal("ranged total bytes")
	}

	// source-assert: 2
	if m.ContentType == nil || *m.ContentType != "text/plain" {
		t.Fatal("ranged content type")
	}
	writeCLI(`{"ContentLength":11}`)
	_, small, e := s.rangedS3(ctx, row, "bucket", "k", 100, nil)
	if e != nil {
		t.Fatal(e)
	}

	// source-assert: 3
	if small.TotalSize() == nil || *small.TotalSize() != 11 {
		t.Fatal("small total bytes")
	}

	// source-assert: 4
	if (S3RangedMeta{}).TotalSize() != nil {
		t.Fatal("default total bytes")
	}
	script := "#!/bin/sh\ncase \"$1 $2\" in\n 's3api get-object') printf 'An error occurred (InvalidRange) when calling the GetObject operation: The requested range is not satisfiable' >&2;exit 254;;\n 's3api head-object') printf '{\"ContentLength\":0,\"ContentType\":\"text/plain\"}';;\nesac\n"
	if e = os.WriteFile(bin, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	_, e = s.PreviewS3(ctx, row, "bucket", "a.txt", nil, nil)

	// source-assert: 5
	if e != nil {
		t.Fatal("InvalidRange did not enter preview head fallback")
	}
	script = strings.ReplaceAll(script, "An error occurred (InvalidRange) when calling the GetObject operation: The requested range is not satisfiable", "NoSuchKey")
	if e = os.WriteFile(bin, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	_, e = s.PreviewS3(ctx, row, "bucket", "a.txt", nil, nil)

	// source-assert: 6
	if e == nil {
		t.Fatal("NoSuchKey incorrectly entered fallback")
	}

}

// Original source: crates/otto-aws/src/s3.rs::preview_kind_and_inline_types; source case SHA256 311490fed799c76dd3c643975442e9d201828f7b294345555933c51034b263ea.
func TestOriginalAWSCase073(t *testing.T) {

	// source-assert: 1
	if S3PreviewKind(ptr("image/png"), "a") != S3Image {
		t.Fatal("preview kind")
	}

	// source-assert: 2
	if S3PreviewKind(ptr("application/pdf"), "a") != S3PDF {
		t.Fatal("preview kind")
	}

	// source-assert: 3
	if S3PreviewKind(ptr("binary/octet-stream"), "logo.SVG") != S3Image {
		t.Fatal("preview kind")
	}

	// source-assert: 4
	if S3PreviewKind(nil, "report.pdf") != S3PDF {
		t.Fatal("preview kind")
	}

	// source-assert: 5
	if S3PreviewKind(ptr("application/zip"), "a.png") != S3Binary {
		t.Fatal("preview kind")
	}

	// source-assert: 6
	if S3InlineContentType(nil, "x.webp") != "image/webp" {
		t.Fatal("inline content type")
	}

	// source-assert: 7
	if S3InlineContentType(ptr("image/gif"), "x.bin") != "image/gif" {
		t.Fatal("inline content type")
	}

	// source-assert: 8
	if S3InlineContentType(ptr("application/octet-stream"), "x.pdf") != "application/pdf" {
		t.Fatal("inline content type")
	}
	p := S3PreviewBytes([]byte{0x89, 'P', 'N', 'G', 0}, ptr("image/png"), ptr(uint64(9)), "a.png")

	// source-assert: 9
	if p.Kind != S3Image {
		t.Fatal("preview kind field")
	}

	// source-assert: 10
	if p.Size == nil || *p.Size != 9 {
		t.Fatal("preview size field")
	}

}

// Original source: crates/otto-aws/src/s3.rs::presign_lifetime_is_clamped; source case SHA256 84a583e44d09e166cdd9b1ae801db28207f71fcc55643217c9dd3537f8f042fe.
func TestOriginalAWSCase074(t *testing.T) {

	// source-assert: 1
	if PresignSeconds(nil) != 3600 {
		t.Fatal("default presign")
	}

	// source-assert: 2
	if PresignSeconds(ptr(uint64(0))) != 1 {
		t.Fatal("zero presign")
	}

	// source-assert: 3
	if PresignSeconds(ptr(uint64(30*24*3600))) != 604800 {
		t.Fatal("maximum presign")
	}

}

// Original source: crates/otto-aws/src/s3.rs::buckets_normalize; source case SHA256 1d291134a8ec810d3e36966ccea89cfcaa15e9509acd62f2371859b192345243.
func TestOriginalAWSCase075(t *testing.T) {
	b := NormalizeS3Buckets(originalAWSJSON(t, `{"Buckets": [{"Name": "logs-prod", "CreationDate": "2021-03-01T10:00:00+00:00"}, {"Name": "assets"}], "Owner": {"ID": "abc"}}`))

	// source-assert: 1
	if len(b) != 2 {
		t.Fatal("bucket field")
	}

	// source-assert: 2
	if b[0].Name != "logs-prod" {
		t.Fatal("bucket field")
	}

	// source-assert: 3
	if b[0].CreationDate == nil || *b[0].CreationDate != "2021-03-01T10:00:00+00:00" {
		t.Fatal("bucket field")
	}

	// source-assert: 4
	if b[1].CreationDate != nil {
		t.Fatal("bucket field")
	}

	// source-assert: 5
	if len(NormalizeS3Buckets(originalAWSJSON(t, `{}`))) != 0 {
		t.Fatal("bucket field")
	}

}

// Original source: crates/otto-aws/src/s3.rs::objects_normalize_prefixes_marker_and_token; source case SHA256 bdbd8a655c32d3b0d3f9ce745f78cdecd8fa38a8620c2cfec6638542e5338d7a.
func TestOriginalAWSCase076(t *testing.T) {
	r := NormalizeS3Objects(originalAWSJSON(t, `{
              "Contents": [
                {"Key": "logs/", "LastModified": "2024-01-01T00:00:00+00:00", "ETag": "\"d41d8\"", "Size": 0, "StorageClass": "STANDARD"},
                {"Key": "logs/app.log", "LastModified": "2024-01-02T00:00:00+00:00", "ETag": "\"abc\"", "Size": 1234, "StorageClass": "STANDARD_IA"}
              ],
              "CommonPrefixes": [{"Prefix": "logs/2024/"}, {"Prefix": "logs/2025/"}],
              "IsTruncated": true,
              "NextToken": "eyJDb250aW51YXRpb25Ub2tlbiI6IG51bGx9"
            }`), "logs/")

	// source-assert: 1
	if !reflect.DeepEqual(r.Prefixes, []string{"logs/2024/", "logs/2025/"}) {
		t.Fatal("object field")
	}

	// source-assert: 2
	if len(r.Objects) != 1 {
		t.Fatal("object field")
	}

	// source-assert: 3
	if r.Objects[0].Key != "logs/app.log" {
		t.Fatal("object field")
	}

	// source-assert: 4
	if r.Objects[0].Size != 1234 {
		t.Fatal("object field")
	}

	// source-assert: 5
	if r.Objects[0].ETag == nil || *r.Objects[0].ETag != "abc" {
		t.Fatal("object field")
	}

	// source-assert: 6
	if r.Objects[0].StorageClass == nil || *r.Objects[0].StorageClass != "STANDARD_IA" {
		t.Fatal("object field")
	}

	// source-assert: 7
	if !r.IsTruncated {
		t.Fatal("object field")
	}

	// source-assert: 8
	if r.NextToken == nil || *r.NextToken != "eyJDb250aW51YXRpb25Ub2tlbiI6IG51bGx9" {
		t.Fatal("object field")
	}
	r = NormalizeS3Objects(originalAWSJSON(t, `{"Contents":[{"Key":"a.txt","Size":1}],"IsTruncated":false}`), "")

	// source-assert: 9
	if r.IsTruncated || r.NextToken != nil {
		t.Fatal("last object page")
	}

	// source-assert: 10
	if r.Objects[0].Key != "a.txt" {
		t.Fatal("last page key")
	}

}

// Original source: crates/otto-aws/src/s3.rs::head_normalize; source case SHA256 d3ac0dad76cf698d17d9acbd981b56e71df6f9a0974ccd0546fde30380ee31b1.
func TestOriginalAWSCase077(t *testing.T) {
	h := NormalizeS3Head("k.json", originalAWSJSON(t, `{"AcceptRanges": "bytes", "LastModified": "2024-05-05T00:00:00+00:00", "ContentLength": 42, "ETag": "\"e\"", "ContentType": "application/json", "Metadata": {"owner": "x"}}`))

	// source-assert: 1
	if h.Size != 42 {
		t.Fatal("head field")
	}

	// source-assert: 2
	if h.ContentType == nil || *h.ContentType != "application/json" {
		t.Fatal("head field")
	}

	// source-assert: 3
	if h.ETag == nil || *h.ETag != "e" {
		t.Fatal("head field")
	}

	// source-assert: 4
	if h.Metadata.(map[string]any)["owner"] != "x" {
		t.Fatal("head field")
	}

	// source-assert: 5
	if h.StorageClass != nil {
		t.Fatal("head field")
	}

}

// Original source: crates/otto-aws/src/s3.rs::texty_detection; source case SHA256 abf577e82c1b0cab806dc51a52463227e7f57b7090c489582544ad5190874cfe.
func TestOriginalAWSCase078(t *testing.T) {

	// source-assert: 1
	if !S3IsText(ptr("text/plain"), "x") {
		t.Fatal("text detection")
	}

	// source-assert: 2
	if !S3IsText(ptr("application/json; charset=utf-8"), "x") {
		t.Fatal("text detection")
	}

	// source-assert: 3
	if !S3IsText(ptr("application/octet-stream"), "app.log") {
		t.Fatal("text detection")
	}

	// source-assert: 4
	if !S3IsText(ptr("binary/octet-stream"), "data.csv") {
		t.Fatal("text detection")
	}

	// source-assert: 5
	if !S3IsText(nil, "conf.yaml") {
		t.Fatal("text detection")
	}

	// source-assert: 6
	if S3IsText(ptr("application/octet-stream"), "app.log.gz") {
		t.Fatal("text detection")
	}

	// source-assert: 7
	if S3IsText(ptr("image/png"), "shot.png") {
		t.Fatal("text detection")
	}

	// source-assert: 8
	if S3IsText(ptr("application/zip"), "a.json") {
		t.Fatal("text detection")
	}

}

// Original source: crates/otto-aws/src/s3.rs::preview_marks_binary_and_truncation; source case SHA256 beb787ef40ba13a90abb19ff6bc1430b1d3e961c2cd31ac5c9c275ba300c7854.
func TestOriginalAWSCase079(t *testing.T) {
	p := S3PreviewBytes([]byte("hello"), ptr("text/plain"), ptr(uint64(10)), "a.txt")

	// source-assert: 1
	if p.Text == nil || *p.Text != "hello" {
		t.Fatal("preview text")
	}

	// source-assert: 2
	if !p.Truncated || p.Binary {
		t.Fatal("text truncation")
	}
	p = S3PreviewBytes([]byte("he\x00llo"), ptr("text/plain"), ptr(uint64(6)), "a.txt")

	// source-assert: 3
	if !p.Binary || p.Text != nil {
		t.Fatal("binary preview")
	}
	v := originalAWSWire(t, p)

	// source-assert: 4
	if v["binary"] != true {
		t.Fatal("binary wire flag")
	}
	p = S3PreviewBytes([]byte("x"), ptr("text/plain"), ptr(uint64(1)), "a.txt")

	// source-assert: 5
	if p.Truncated {
		t.Fatal("small preview truncated")
	}
	_, hasBinary := originalAWSWire(t, p)["binary"]

	// source-assert: 6
	if hasBinary {
		t.Fatal("false binary field must be absent")
	}

}

// Original source: crates/otto-aws/src/s3.rs::validators; source case SHA256 6426724c8878d1c1154164ee41340f15a839f003c5b714f67aa4de4df80bec48.
func TestOriginalAWSCase080(t *testing.T) {

	// source-assert: 1
	if ValidateS3Bucket("my-bucket.01") != nil {
		t.Fatal("S3 validation")
	}

	// source-assert: 2
	if ValidateS3Bucket("My_Bucket") == nil {
		t.Fatal("S3 validation")
	}

	// source-assert: 3
	if ValidateS3Bucket("ab") == nil {
		t.Fatal("S3 validation")
	}

	// source-assert: 4
	if ValidateS3Key("a/b c.txt") != nil {
		t.Fatal("S3 validation")
	}

	// source-assert: 5
	if ValidateS3Key("") == nil {
		t.Fatal("S3 validation")
	}

	// source-assert: 6
	if ValidateS3Key("a\nb") == nil {
		t.Fatal("S3 validation")
	}

}

// Original source: crates/otto-aws/src/s3.rs::orphan_upload_ids_only_match_this_key_and_this_attempt; source case SHA256 d11d8144eaf98f6d394edda49ad9902f5f36652a60e79009e45d59571b1ddd68.
func TestOriginalAWSCase081(t *testing.T) {
	since, e := chronotime.ParseRFC3339("2026-10-03T10:00:00Z")
	if e != nil {
		t.Fatal(e)
	}
	v := originalAWSJSON(t, `{"Uploads":[{"Key":"a/b.bin","UploadId":"mine","Initiated":"2026-10-03T10:00:05+00:00"},{"Key":"a/b.bin","UploadId":"older","Initiated":"2026-10-03T09:00:00+00:00"},{"Key":"a/b.bin.bak","UploadId":"other-key","Initiated":"2026-10-03T10:00:05+00:00"},{"Key":"a/b.bin","UploadId":"no-time"}]}`)

	// source-assert: 1
	if !reflect.DeepEqual(OrphanS3UploadIDs(v, "a/b.bin", since), []string{"mine"}) {
		t.Fatal("orphan exact key/attempt")
	}

	// source-assert: 2
	if len(OrphanS3UploadIDs(originalAWSJSON(t, `{}`), "a/b.bin", since)) != 0 {
		t.Fatal("no orphan uploads")
	}

}
