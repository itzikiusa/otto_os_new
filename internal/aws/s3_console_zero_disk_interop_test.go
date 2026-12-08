//go:build otto_aws_cli_interop

package aws

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// Frozen actual RED function, extracted byte-for-byte from the qualified packet.
func TestOfficialCLIContentLengthStreamHasNoTransientPayloadFiles(t *testing.T) {
	binary := managedCreateOnlyOfficialCLI(t)
	for _, size := range []int{0, 256, 6*1024*1024 + 3} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			s, user, _, _ := serviceFixture(t)
			payload := make([]byte, size)
			for i := range payload {
				payload[i] = byte(i)
			}
			var observed, parts atomic.Int32
			var received atomic.Int64
			inspect := func() {
				dirs, err := filepath.Glob(filepath.Join(s.dataDir, "s3-owned-upload-*"))
				if err != nil {
					t.Error(err)
					return
				}
				for _, dir := range dirs {
					entries, err := os.ReadDir(dir)
					if err != nil {
						t.Error(err)
						continue
					}
					for _, entry := range entries {
						// No explicit addressing override is used on the HTTP console path.
						// Payload parts and completion manifests must not be transient files.
						if entry.Name() == "part" || entry.Name() == "complete.json" {
							observed.Add(1)
							t.Errorf("zero-disk stream created transient %s", filepath.Join(dir, entry.Name()))
						}
					}
				}
			}
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				inspect()
				q := r.URL.Query()
				w.Header().Set("Content-Type", "application/xml")
				switch {
				case r.Method == "POST" && q.Has("uploads"):
					fmt.Fprint(w, `<InitiateMultipartUploadResult><UploadId>only-this-upload</UploadId></InitiateMultipartUploadResult>`)
				case r.Method == "PUT":
					if size > 0 && q.Get("uploadId") != "only-this-upload" {
						t.Error("part identity changed")
						w.WriteHeader(400)
						return
					}
					raw, err := io.ReadAll(io.LimitReader(r.Body, 5*1024*1024+1))
					if err != nil {
						t.Error(err)
						w.WriteHeader(400)
						return
					}
					offset := int(received.Load())
					if offset+len(raw) > len(payload) || !bytes.Equal(raw, payload[offset:offset+len(raw)]) {
						t.Error("actual native payload differs")
						w.WriteHeader(400)
						return
					}
					received.Add(int64(len(raw)))
					parts.Add(1)
					w.Header().Set("ETag", `"owned-part"`)
				case r.Method == "POST" && q.Get("uploadId") == "only-this-upload":
					raw, err := io.ReadAll(io.LimitReader(r.Body, 128*1024))
					if err != nil || !bytes.Contains(raw, []byte("owned-part")) {
						t.Error("completion manifest lost ETag", err)
						w.WriteHeader(400)
						return
					}
					fmt.Fprint(w, `<CompleteMultipartUploadResult><ETag>owned-object</ETag></CompleteMultipartUploadResult>`)
				case r.Method == "DELETE":
					if q.Get("uploadId") != "only-this-upload" {
						t.Error("foreign abort")
					}
					w.WriteHeader(204)
				default:
					t.Error("unexpected native S3 request", r.Method, r.URL)
					w.WriteHeader(400)
				}
			}))
			defer peer.Close()
			account, err := s.Create(context.Background(), user.ID, UpsertAccountRequest{Name: ptr("zero-disk-stream"), AuthMode: ptr(AccessKeys), AccessKeyID: ptr("AKIAFIXTUREONLY"), SecretAccessKey: ptr("private-zero-disk-key"), EndpointURL: ptr(peer.URL)})
			if err != nil {
				t.Fatal(err)
			}
			row, err := s.Repo.Get(context.Background(), account.ID)
			if err != nil {
				t.Fatal(err)
			}
			// Account fixture setup completed before selecting the official CLI. Only S3
			// traffic below uses it; no STS call can leave this owned endpoint.
			s.binary = func() (string, error) { return binary, nil }
			home, tmp := t.TempDir(), t.TempDir()
			s.runner = NewRunner([]string{"PATH=/usr/bin:/bin", "HOME=" + home, "TMPDIR=" + tmp, "AWS_CONFIG_FILE=/dev/null", "AWS_SHARED_CREDENTIALS_FILE=/dev/null", "AWS_EC2_METADATA_DISABLED=true", "AWS_REQUEST_CHECKSUM_CALCULATION=WHEN_REQUIRED", "AWS_MAX_ATTEMPTS=1"})
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			sent, err := s.UploadS3Stream(ctx, row, "fixture-bucket", "bytes.bin", io.NopCloser(bytes.NewReader(payload)), uint64(size), nil, nil)
			if err != nil || sent != uint64(size) {
				t.Fatal("native transfer did not complete", sent, err)
			}
			if received.Load() != int64(size) || parts.Load() == 0 {
				t.Fatal("actual CLI upload not observed", received.Load(), parts.Load())
			}
			if observed.Load() != 0 {
				t.Fatalf("observed %d transient payload/control file instances during native transfer", observed.Load())
			}
		})
	}
}
