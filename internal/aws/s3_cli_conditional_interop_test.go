//go:build otto_aws_cli_interop

package aws

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/connectionsrepo"
)

// This opt-in gate executes the exact privately acquired, signed official CLI.
// Its synthetic account can reach only its per-test loopback endpoint.
func TestOfficialCLIConditionalStreamPublication(t *testing.T) {
	binary := os.Getenv("OTTO_AWS_CLI_INTEROP_BIN")
	digest := os.Getenv("OTTO_AWS_CLI_INTEROP_SHA256")
	if binary == "" || digest == "" {
		t.Fatal("set OTTO_AWS_CLI_INTEROP_BIN and OTTO_AWS_CLI_INTEROP_SHA256 for the explicit AWS CLI 2.38.5 fixture")
	}
	if !filepath.IsAbs(binary) || filepath.Clean(binary) != binary {
		t.Fatal("OTTO_AWS_CLI_INTEROP_BIN must be an absolute canonical executable path")
	}
	canonical, err := filepath.EvalSymlinks(binary)
	if err != nil || canonical != binary {
		t.Fatal("OTTO_AWS_CLI_INTEROP_BIN must resolve to itself without symlinks", err)
	}
	decoded, err := hex.DecodeString(digest)
	if err != nil || len(decoded) != sha256.Size || hex.EncodeToString(decoded) != digest {
		t.Fatal("OTTO_AWS_CLI_INTEROP_SHA256 must be a complete lowercase SHA-256 digest")
	}
	info, err := os.Stat(binary)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		t.Fatal("AWS CLI fixture must be a regular executable", err)
	}
	file, err := os.Open(binary)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	_, err = io.Copy(h, file)
	closeErr := file.Close()
	if err != nil || closeErr != nil || hex.EncodeToString(h.Sum(nil)) != digest {
		t.Fatal("official CLI artifact mismatch", err, closeErr)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	cmd := exec.CommandContext(ctx, binary, "--version")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + t.TempDir(), "AWS_EC2_METADATA_DISABLED=true"}
	version, err := cmd.CombinedOutput()
	cancel()
	if err != nil || !strings.HasPrefix(string(version), "aws-cli/2.38.5 ") {
		t.Fatal("actual pinned CLI version", string(version), err)
	}
	for _, tc := range []struct {
		name                string
		size                int64
		conflict, overwrite bool
	}{
		{name: "single-new", size: 17}, {name: "single-concurrent", size: 17, conflict: true},
		{name: "multipart-new", size: 6 * 1024 * 1024}, {name: "multipart-concurrent", size: 6 * 1024 * 1024, conflict: true},
		{name: "multipart-explicit-overwrite", size: 6 * 1024 * 1024, conflict: true, overwrite: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var received int64
			var parts, finals, aborts, initiated int
			existing := tc.conflict
			published := "concurrent writer data"
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				q := r.URL.Query()
				w.Header().Set("Content-Type", "application/xml")
				if r.URL.Path != "/fixture-bucket/object.bin" && !(r.Method == "GET" && r.URL.Path == "/fixture-bucket") {
					t.Errorf("unexpected S3 path %q", r.URL.Path)
					w.WriteHeader(400)
					return
				}
				if r.Method == "POST" && q.Has("uploads") {
					initiated++
					fmt.Fprint(w, `<InitiateMultipartUploadResult><Bucket>fixture-bucket</Bucket><Key>object.bin</Key><UploadId>private-upload</UploadId></InitiateMultipartUploadResult>`)
					return
				}
				if r.Method == "PUT" && q.Get("partNumber") != "" {
					if r.Header.Get("If-None-Match") != "" {
						t.Error("condition belongs on publication, not UploadPart")
					}
					n, e := io.Copy(io.Discard, r.Body)
					if e != nil {
						t.Error(e)
					}
					received += n
					parts++
					w.Header().Set("ETag", `"fixture-part"`)
					return
				}
				if r.Method == "DELETE" && q.Get("uploadId") != "" {
					aborts++
					w.WriteHeader(204)
					return
				}
				if r.Method == "GET" && q.Has("uploads") {
					fmt.Fprint(w, `<ListMultipartUploadsResult><Bucket>fixture-bucket</Bucket><IsTruncated>false</IsTruncated></ListMultipartUploadsResult>`)
					return
				}
				if (r.Method == "PUT" && q.Get("uploadId") == "") || (r.Method == "POST" && q.Get("uploadId") != "") {
					finals++
					condition := r.Header.Get("If-None-Match")
					if condition != "*" && !tc.overwrite {
						t.Error("final publication lacks atomic If-None-Match", condition)
					}
					if tc.overwrite && condition != "" {
						t.Error("explicit overwrite unexpectedly conditional")
					}
					signedHeaders := r.URL.Query().Get("X-Amz-SignedHeaders")
					if tc.overwrite {
						if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") {
							t.Error("explicit CLI upload not signed")
						}
					} else if r.URL.Query().Get("X-Amz-Algorithm") != "AWS4-HMAC-SHA256" || !strings.Contains(signedHeaders, "if-none-match") || r.URL.Query().Get("X-Amz-Signature") == "" {
						t.Error("publication condition was not covered by SigV4")
					}
					n, e := io.Copy(io.Discard, r.Body)
					if e != nil {
						t.Error(e)
					}
					if r.Method == "PUT" {
						received += n
					}
					if existing && condition == "*" {
						w.WriteHeader(412)
						fmt.Fprint(w, `<Error><Code>PreconditionFailed</Code><Message>concurrent object exists</Message></Error>`)
						return
					}
					existing = true
					published = "fixture upload"
					w.Header().Set("ETag", `"fixture-object"`)
					if r.Method == "POST" {
						fmt.Fprint(w, `<CompleteMultipartUploadResult><Location>fixture</Location><Bucket>fixture-bucket</Bucket><Key>object.bin</Key><ETag>"fixture-object"</ETag></CompleteMultipartUploadResult>`)
					}
					return
				}
				t.Errorf("unexpected S3 request %s %s", r.Method, r.URL)
				w.WriteHeader(400)
			}))
			s, user, secret, _ := serviceFixture(t)
			defer func() { s.Close(); peer.Close() }()
			home := t.TempDir()
			config := filepath.Join(home, "config")
			if err := os.WriteFile(config, []byte("[default]\ns3 =\n    preferred_transfer_client = classic\n    multipart_threshold = 1MB\n    multipart_chunksize = 5MB\n    max_concurrent_requests = 2\n    addressing_style = path\n"), 0600); err != nil {
				t.Fatal(err)
			}
			s.binary = func() (string, error) { return binary, nil }
			s.runner = NewRunner([]string{"PATH=/usr/bin:/bin", "HOME=" + home, "AWS_CONFIG_FILE=" + config, "AWS_SHARED_CREDENTIALS_FILE=" + filepath.Join(home, "absent"), "AWS_EC2_METADATA_DISABLED=true", "AWS_MAX_ATTEMPTS=1", "AWS_RETRY_MODE=standard", "AWS_REQUEST_CHECKSUM_CALCULATION=when_required", "AWS_RESPONSE_CHECKSUM_VALIDATION=when_required"})
			ref := "private-cli-peer"
			if err := secret.Put(ref, `{"secret_access_key":"private-fixture-key"}`); err != nil {
				t.Fatal(err)
			}
			params, _ := json.Marshal(map[string]string{"access_key_id": "AKIAFIXTUREONLY", "endpoint_url": peer.URL})
			row, err := s.Repo.Create(context.Background(), NewAccount{Name: "private CLI peer", AuthMode: "access_keys", Region: "us-east-1", Params: params, SecretRef: &ref, Environment: connectionsrepo.Dev, CreatedBy: &user.ID})
			if err != nil {
				t.Fatal(err)
			}
			upload := func(ctx context.Context, a AccountRow, bucket, key string, body io.ReadCloser, length uint64, contentType, region *string) (uint64, error) {
				return s.UploadS3CreateOnly(ctx, a, bucket, key, body, length, contentType, region, true)
			}
			if tc.overwrite {
				upload = s.UploadS3Stream
			}
			artifact, err := os.OpenFile(filepath.Join(home, "completed-export"), os.O_CREATE|os.O_RDWR|os.O_EXCL, 0600)
			if err != nil {
				t.Fatal(err)
			}
			defer artifact.Close()
			if _, err = io.Copy(artifact, io.LimitReader(cliPeerConstantReader{}, tc.size)); err != nil {
				t.Fatal(err)
			}
			if _, err = artifact.Seek(0, io.SeekStart); err != nil {
				t.Fatal(err)
			}
			uploadCtx, stop := context.WithTimeout(context.Background(), 30*time.Second)
			sent, uploadErr := upload(uploadCtx, row, "fixture-bucket", "object.bin", artifact, uint64(tc.size), nil, nil)
			stop()
			// Join the original CLI and any orphan-abort owner before inspecting receipts.
			s.Close()
			mu.Lock()
			defer mu.Unlock()
			if finals != 1 || received != tc.size {
				t.Fatalf("actual final requests=%d received=%d expected=%d error=%v", finals, received, tc.size, uploadErr)
			}
			if tc.size > 1024*1024 && (initiated != 1 || parts != 2) {
				t.Fatalf("stdin multipart path not exercised: initiated=%d parts=%d", initiated, parts)
			}
			if tc.conflict && !tc.overwrite {
				if uploadErr == nil || published != "concurrent writer data" {
					t.Fatal("conditional conflict was hidden or original object changed", uploadErr, published)
				}
				if tc.size > 1024*1024 && aborts < 1 {
					t.Fatal("failed multipart upload not aborted")
				}
			} else if uploadErr != nil || sent != uint64(tc.size) || published != "fixture upload" {
				t.Fatal("actual CLI publication failed", sent, uploadErr, published)
			}
		})
	}
}

type cliPeerConstantReader struct{}

func (cliPeerConstantReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
	}
	return len(p), nil
}
