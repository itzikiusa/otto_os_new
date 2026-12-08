//go:build otto_aws_cli_interop

package aws

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/connectionsrepo"
	"otto/internal/core"
)

// Independent additive qualification: every case calls the NEW CLI-managed
// create-only API. The old five-case/direct-file suite remains byte-for-byte.
func TestOfficialCLIManagedCreateOnlyPublication(t *testing.T) {
	binary := managedCreateOnlyOfficialCLI(t)
	for _, tc := range []struct {
		name     string
		size     int64
		conflict bool
	}{
		{"small-new", 17, false}, {"small-concurrent", 17, true},
		{"multipart-new", 6 * 1024 * 1024, false}, {"multipart-concurrent", 6 * 1024 * 1024, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const accessKey = "AKIAFIXTUREONLY"
			const secretKey = "private-cli-managed-key"
			const sessionToken = "private-cli-managed-token"
			const uploadID = "only-this-cli-upload"
			const foreignID = "foreign-concurrent-upload"
			const key = "--profile=owned-object.bin"
			var mu sync.Mutex
			initiated, finals, aborts := 0, 0, 0
			var received int64
			partSizes := map[int]int64{}
			published := "concurrent writer data"
			foreignPending := true
			publishedNow := false
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				w.Header().Set("Content-Type", "application/xml")
				if r.URL.Path != "/fixture-bucket/"+key {
					t.Errorf("object key changed: %q", r.URL.Path)
					w.WriteHeader(400)
					return
				}
				q := r.URL.Query()
				if r.Method == "PUT" && q.Get("partNumber") != "" {
					if q.Get("uploadId") != uploadID || r.Header.Get("If-None-Match") != "" {
						t.Error("part ownership or premature publication condition changed")
					}
					number, e := strconv.Atoi(q.Get("partNumber"))
					if e != nil || number < 1 || number > 2 {
						t.Error("invalid part number", q.Get("partNumber"))
						w.WriteHeader(400)
						return
					}
					if _, exists := partSizes[number]; exists {
						t.Error("unexpected repeated part", number)
					}
					h := sha256.New()
					var count int64
					buf := make([]byte, 64*1024)
					for {
						n, e := r.Body.Read(buf)
						if n > 0 {
							for _, b := range buf[:n] {
								if b != 'x' {
									t.Error("part payload changed")
									w.WriteHeader(400)
									return
								}
							}
							_, _ = h.Write(buf[:n])
							count += int64(n)
						}
						if e == io.EOF {
							break
						}
						if e != nil {
							t.Error("part read failed", e)
							w.WriteHeader(400)
							return
						}
					}
					if count != r.ContentLength {
						t.Error("part Content-Length changed", count, r.ContentLength)
					}
					expected := tc.size
					if number == 1 && expected > 5*1024*1024 {
						expected = 5 * 1024 * 1024
					}
					if number == 2 {
						expected = tc.size - 5*1024*1024
					}
					if count != expected {
						t.Error("part boundary changed", number, count, expected)
					}
					verifyManagedCLIHeaderSignature(t, r, accessKey, secretKey, sessionToken, hex.EncodeToString(h.Sum(nil)), false)
					partSizes[number] = count
					received += count
					w.Header().Set("ETag", fmt.Sprintf(`"fixture-part-%d"`, number))
					return
				}
				raw, e := io.ReadAll(io.LimitReader(r.Body, 1024*1024+1))
				if e != nil || len(raw) > 1024*1024 {
					t.Error("invalid control request body", e)
					w.WriteHeader(400)
					return
				}
				sum := sha256.Sum256(raw)
				final := r.Method == "POST" && q.Get("uploadId") != ""
				verifyManagedCLIHeaderSignature(t, r, accessKey, secretKey, sessionToken, hex.EncodeToString(sum[:]), final)
				switch {
				case r.Method == "POST" && q.Has("uploads"):
					initiated++
					if len(raw) != 0 {
						t.Error("initiation unexpectedly included payload")
					}
					fmt.Fprintf(w, `<InitiateMultipartUploadResult><Bucket>fixture-bucket</Bucket><Key>%s</Key><UploadId>%s</UploadId></InitiateMultipartUploadResult>`, key, uploadID)
				case final:
					finals++
					if q.Get("uploadId") != uploadID || r.Header.Get("If-None-Match") != "*" {
						t.Error("final publication is unconditional or uses unowned UploadId")
					}
					var manifest struct {
						Parts []struct {
							Number int    `xml:"PartNumber"`
							ETag   string `xml:"ETag"`
						} `xml:"Part"`
					}
					if e = xml.Unmarshal(raw, &manifest); e != nil {
						t.Error("completion is not actual CLI XML", e)
					}
					if len(manifest.Parts) != len(partSizes) {
						t.Error("completion omitted uploaded parts", len(manifest.Parts), len(partSizes))
					}
					for i, p := range manifest.Parts {
						if p.Number != i+1 || p.ETag != fmt.Sprintf(`"fixture-part-%d"`, p.Number) {
							t.Error("completion lost exact ordered part ETag", p.Number, p.ETag)
						}
					}
					if tc.conflict {
						w.WriteHeader(412)
						fmt.Fprint(w, `<Error><Code>PreconditionFailed</Code><Message>concurrent object exists</Message></Error>`)
						return
					}
					published = "fixture upload"
					publishedNow = true
					fmt.Fprint(w, `<CompleteMultipartUploadResult><Bucket>fixture-bucket</Bucket><Key>object.bin</Key><ETag>"fixture-object"</ETag></CompleteMultipartUploadResult>`)
				case r.Method == "DELETE":
					if q.Get("uploadId") == foreignID {
						foreignPending = false
					}
					if q.Get("uploadId") != uploadID {
						t.Error("aborted someone else's multipart upload", q.Get("uploadId"))
					}
					aborts++
					w.WriteHeader(204)
				default:
					t.Error("unexpected CLI data-plane operation", r.Method, q)
					w.WriteHeader(400)
				}
			}))
			s, user, secret, _ := serviceFixture(t)
			defer func() { s.Close(); peer.Close() }()
			home := t.TempDir()
			config := filepath.Join(home, "config")
			const originalConfig = "[default]\ns3 =\n    preferred_transfer_client = classic\n    multipart_threshold = 1MB\n    multipart_chunksize = 5MB\n    max_concurrent_requests = 2\n    addressing_style = virtual\n"
			if e := os.WriteFile(config, []byte(originalConfig), 0600); e != nil {
				t.Fatal(e)
			}
			s.binary = func() (string, error) { return binary, nil }
			s.runner = NewRunner([]string{"PATH=/usr/bin:/bin", "HOME=" + home, "AWS_CONFIG_FILE=" + config, "AWS_SHARED_CREDENTIALS_FILE=" + filepath.Join(home, "absent"), "AWS_EC2_METADATA_DISABLED=true", "AWS_MAX_ATTEMPTS=1", "AWS_RETRY_MODE=standard", "AWS_REQUEST_CHECKSUM_CALCULATION=when_required", "AWS_RESPONSE_CHECKSUM_VALIDATION=when_required"})
			ref := "private-cli-managed-peer"
			credentials, _ := json.Marshal(map[string]string{"secret_access_key": secretKey, "session_token": sessionToken})
			if e := secret.Put(ref, string(credentials)); e != nil {
				t.Fatal(e)
			}
			params, _ := json.Marshal(map[string]string{"access_key_id": accessKey, "endpoint_url": peer.URL})
			account, e := s.Repo.Create(context.Background(), NewAccount{Name: "private CLI-managed conditional peer", AuthMode: "access_keys", Region: "us-east-1", Params: params, SecretRef: &ref, Environment: connectionsrepo.Dev, CreatedBy: &user.ID})
			if e != nil {
				t.Fatal(e)
			}
			artifact, e := os.OpenFile(filepath.Join(home, "completed-export"), os.O_CREATE|os.O_RDWR|os.O_EXCL, 0600)
			if e != nil {
				t.Fatal(e)
			}
			defer artifact.Close()
			if _, e = io.Copy(artifact, io.LimitReader(cliPeerConstantReader{}, tc.size)); e != nil {
				t.Fatal(e)
			}
			if _, e = artifact.Seek(0, io.SeekStart); e != nil {
				t.Fatal(e)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			// The explicit call is essential: never substitute the old direct uploader.
			sent, uploadErr := s.UploadS3CLIArtifact(ctx, account, "fixture-bucket", key, artifact, uint64(tc.size), nil, nil, true, true)
			cancel()
			s.Close()
			mu.Lock()
			defer mu.Unlock()
			wantParts := 1
			if tc.size > 5*1024*1024 {
				wantParts = 2
			}
			if initiated != 1 || len(partSizes) != wantParts || finals != 1 || received != tc.size {
				t.Fatalf("CLI-managed branch missing: init=%d parts=%d final=%d received=%d/%d error=%v", initiated, len(partSizes), finals, received, tc.size, uploadErr)
			}
			if !foreignPending {
				t.Fatal("unrelated incomplete upload was changed")
			}
			if tc.conflict {
				var typed core.Error
				if uploadErr == nil || !errors.As(uploadErr, &typed) || typed.Kind != core.Conflict || sent != 0 || publishedNow || published != "concurrent writer data" || aborts != 1 {
					t.Fatalf("conditional conflict/owned abort lost: sent=%d error=%v published=%q aborts=%d", sent, uploadErr, published, aborts)
				}
			} else if uploadErr != nil || sent != uint64(tc.size) || !publishedNow || published != "fixture upload" || aborts != 0 {
				t.Fatalf("actual CLI create-only failed sent=%d error=%v published=%q aborts=%d", sent, uploadErr, published, aborts)
			}
			if raw, e := os.ReadFile(config); e != nil || string(raw) != originalConfig {
				t.Fatal("original profile config bytes changed", e)
			}
			if dirs, e := filepath.Glob(filepath.Join(s.dataDir, "s3-owned-upload-*")); e != nil || len(dirs) != 0 {
				t.Fatal("owned part/config/manifest survived original CLI joins", dirs, e)
			}
		})
	}
}

func managedCreateOnlyOfficialCLI(t *testing.T) string {
	t.Helper()
	binary, digest := os.Getenv("OTTO_AWS_CLI_INTEROP_BIN"), os.Getenv("OTTO_AWS_CLI_INTEROP_SHA256")
	if !filepath.IsAbs(binary) || filepath.Clean(binary) != binary {
		t.Fatal("require canonical absolute OTTO_AWS_CLI_INTEROP_BIN")
	}
	canonical, e := filepath.EvalSymlinks(binary)
	if e != nil || canonical != binary {
		t.Fatal("CLI fixture must resolve to itself", e)
	}
	decoded, e := hex.DecodeString(digest)
	if e != nil || len(decoded) != sha256.Size || hex.EncodeToString(decoded) != digest {
		t.Fatal("require exact lowercase OTTO_AWS_CLI_INTEROP_SHA256")
	}
	file, e := os.Open(binary)
	if e != nil {
		t.Fatal(e)
	}
	info, e := file.Stat()
	if e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		file.Close()
		t.Fatal("CLI fixture must be regular executable", e)
	}
	h := sha256.New()
	_, readErr := io.Copy(h, file)
	closeErr := file.Close()
	if readErr != nil || closeErr != nil || hex.EncodeToString(h.Sum(nil)) != digest {
		t.Fatal("official CLI artifact changed", readErr, closeErr)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "--version")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + t.TempDir(), "AWS_EC2_METADATA_DISABLED=true"}
	out, e := cmd.CombinedOutput()
	if e != nil || !strings.HasPrefix(string(out), "aws-cli/2.38.5 ") {
		t.Fatal("actual pinned CLI version differs", string(out), e)
	}
	return binary
}

// Verify the actual Authorization HEADER signature independently using the
// fixture key. This distinguishes header signing from presigned query signing
// and proves If-None-Match is inside the authenticated canonical header set.
func verifyManagedCLIHeaderSignature(t *testing.T, r *http.Request, access, secret, token, payloadDigest string, requireCondition bool) {
	t.Helper()
	if r.URL.Query().Get("X-Amz-Signature") != "" {
		t.Error("CLI unexpectedly used presigned query instead of header SigV4")
	}
	header := r.Header.Get("Authorization")
	const algorithm = "AWS4-HMAC-SHA256 "
	if !strings.HasPrefix(header, algorithm) {
		t.Error("CLI request missing header SigV4")
		return
	}
	fields := map[string]string{}
	for _, entry := range strings.Split(strings.TrimPrefix(header, algorithm), ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(entry), "=")
		if ok {
			fields[k] = v
		}
	}
	credential := strings.Split(fields["Credential"], "/")
	if len(credential) != 5 || credential[0] != access || credential[2] != "us-east-1" || credential[3] != "s3" || credential[4] != "aws4_request" {
		t.Error("CLI credential scope changed")
		return
	}
	names := strings.Split(fields["SignedHeaders"], ";")
	present := map[string]bool{}
	var canonical strings.Builder
	for _, name := range names {
		if name == "" || present[name] {
			t.Error("invalid signed header list")
			return
		}
		present[name] = true
		value := strings.Join(r.Header.Values(name), ",")
		if name == "host" {
			value = r.Host
		}
		if name == "content-length" {
			value = strconv.FormatInt(r.ContentLength, 10)
		}
		canonical.WriteString(name + ":" + strings.Join(strings.Fields(value), " ") + "\n")
	}
	if requireCondition && (!present["if-none-match"] || r.Header.Get("If-None-Match") != "*") {
		t.Error("publication If-None-Match is absent from actual signed header set")
	}
	if !present["host"] || !present["x-amz-date"] || !present["x-amz-security-token"] || r.Header.Get("X-Amz-Security-Token") != token {
		t.Error("CLI host/date/session-token not signed or preserved")
	}
	payload := r.Header.Get("X-Amz-Content-Sha256")
	if payload == "" {
		payload = payloadDigest
	}
	if payload != "UNSIGNED-PAYLOAD" && payload != payloadDigest {
		t.Error("actual payload hash differs")
		return
	}
	request := r.Method + "\n" + r.URL.EscapedPath() + "\n" + r.URL.Query().Encode() + "\n" + canonical.String() + "\n" + fields["SignedHeaders"] + "\n" + payload
	requestDigest := sha256.Sum256([]byte(request))
	date := r.Header.Get("X-Amz-Date")
	if len(date) < 8 || credential[1] != date[:8] {
		t.Error("CLI signing date/scope differs")
		return
	}
	mac := func(key []byte, value string) []byte {
		h := hmac.New(sha256.New, key)
		_, _ = h.Write([]byte(value))
		return h.Sum(nil)
	}
	signing := mac([]byte("AWS4"+secret), credential[1])
	signing = mac(signing, credential[2])
	signing = mac(signing, "s3")
	signing = mac(signing, "aws4_request")
	expected := hex.EncodeToString(mac(signing, "AWS4-HMAC-SHA256\n"+date+"\n"+strings.Join(credential[1:], "/")+"\n"+hex.EncodeToString(requestDigest[:])))
	if fields["Signature"] != expected {
		t.Error("actual CLI Authorization signature does not authenticate the observed method/path/query/headers/payload")
	}
}
