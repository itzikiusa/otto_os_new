package aws

import (
	"context"
	"os"
	"otto/internal/core"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourceS3NormalizersAndPreviewRules(t *testing.T) {
	v, _ := ParseStdout(`{"CommonPrefixes":[{"Prefix":"a/"}],"Contents":[{"Key":"prefix/","Size":0},{"Key":"prefix/a.json","Size":12,"ETag":"\"tag\""}],"NextContinuationToken":"next"}`)
	o := NormalizeS3Objects(v, "prefix/")
	if len(o.Objects) != 1 || o.Objects[0].ETag == nil || *o.Objects[0].ETag != "tag" || !o.IsTruncated {
		t.Fatal(o)
	}
	for _, key := range []string{"x.json", "x.CSV", "x.env"} {
		if !S3IsText(nil, key) {
			t.Fatal(key)
		}
	}
	if S3IsText(nil, "x.json.gz") || S3IsText(ptr("image/png"), "x.txt") {
		t.Fatal("binary text")
	}
	if S3PreviewKind(ptr("application/octet-stream"), "x.PDF") != S3PDF || S3InlineContentType(nil, "x.svg") != "image/svg+xml" {
		t.Fatal("inline kind")
	}
	size := uint64(10)
	p := S3PreviewBytes([]byte("hi"), ptr("text/plain"), &size, "x")
	if p.Text == nil || *p.Text != "hi" || !p.Truncated || p.Binary {
		t.Fatal(p)
	}
	p = S3PreviewBytes([]byte{0}, ptr("text/plain"), nil, "x")
	if !p.Binary || p.Text != nil {
		t.Fatal(p)
	}
	if ValidateS3Key("../allowed/source-key") == nil {
	} else {
		t.Fatal("source only rejects control/empty/length")
	}
	if ValidateS3Key("x\n") == nil || ValidateS3Bucket("UPPER") == nil {
		t.Fatal("validation")
	}
	for _, bad := range []string{"../etc", "x/y", "", "abc"} {
		if _, e := OwnedFile("/data/kube", bad, "yaml"); e == nil {
			t.Fatal(bad)
		}
	}
	if _, e := OwnedFile("/data/kube", core.NewID(), "yaml"); e != nil {
		t.Fatal(e)
	}
	if PresignSeconds(nil) != 3600 || PresignSeconds(ptr(uint64(0))) != 1 || PresignSeconds(ptr(^uint64(0))) != 604800 {
		t.Fatal("presign clamp")
	}
}
func TestSourceS3PreviewOneSpawnAndSafeScratch(t *testing.T) {
	s, root, _, _ := serviceFixture(t)
	ctx := context.Background()
	a, e := s.Create(ctx, root.ID, UpsertAccountRequest{Name: ptr("keys"), AuthMode: ptr(AccessKeys), AccessKeyID: ptr("A"), SecretAccessKey: ptr("private")})
	if e != nil {
		t.Fatal(e)
	}
	row, e := s.Repo.Get(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	bin, _ := s.binary()
	script := `#!/bin/sh
case "$2" in
 get-object) printf 'hello' > "$9"; printf '{"ContentType":"text/plain","ContentRange":"bytes 0-4/12","ContentLength":5}' ;;
 head-object) printf '{"ContentType":"application/octet-stream","ContentLength":12}' ;;
 list-buckets) printf '{"Buckets":[{"Name":"private-bucket"}]}' ;;
 list-objects-v2) printf '{"Contents":[{"Key":"a.txt","Size":12}]}' ;;
 *) printf '{}';;
esac
`
	if e := os.WriteFile(bin, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	before := s.runner.Stats().SpawnedTotal
	p, e := s.PreviewS3(ctx, row, "private-bucket", "../sample.txt", nil, nil)
	if e != nil || p.Text == nil || *p.Text != "hello" || !p.Truncated {
		t.Fatal(p, e)
	}
	if s.runner.Stats().SpawnedTotal != before+1 {
		t.Fatal("text preview did not use one child")
	}
	entries, e := os.ReadDir(filepath.Join(s.dataDir, "tmp"))
	if e != nil || len(entries) != 0 {
		t.Fatal("scratch leak", entries, e)
	}
	if buckets, e := s.ListS3Buckets(ctx, row, nil); e != nil || len(buckets.Buckets) != 1 {
		t.Fatal(buckets, e)
	}
	if objects, e := s.ListS3Objects(ctx, row, "private-bucket", S3ObjectsQuery{}); e != nil || len(objects.Objects) != 1 {
		t.Fatal(objects, e)
	}
	if strings.Contains(string(row.Params), "private-secret") {
		t.Fatal("secret row")
	}
}
func TestSourceS3PreviewLossyUTF8Groups(t *testing.T) {
	for _, tc := range []struct {
		raw  []byte
		want string
	}{{[]byte{0xff, 0xff}, "��"}, {[]byte{0xe2, 0x82}, "�"}, {[]byte{0xe2, 0x82, 'a'}, "�a"}} {
		p := S3PreviewBytes(tc.raw, ptr("text/plain"), nil, "x.txt")
		if p.Text == nil || *p.Text != tc.want {
			t.Fatal(p, tc.want)
		}
	}
}
