package aws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"otto/internal/connectionsrepo"
	"otto/internal/core"
)

func TestS3CreateOnlyPublicationFailureOwnership(t *testing.T) {
	for _, tc := range []struct {
		name                                    string
		partStatus, completeStatus, abortStatus int
		complete                                string
		wantConflict, success, cancelPart       bool
	}{
		{name: "success", complete: `<CompleteMultipartUploadResult><ETag>"done"</ETag></CompleteMultipartUploadResult>`, success: true},
		{name: "embedded-error-200", complete: `<Error><Code>InternalError</Code></Error>`},
		{name: "embedded-conflict-200", complete: `<Error><Code>ConditionalRequestConflict</Code></Error>`, wantConflict: true},
		{name: "precondition-412", completeStatus: 412, wantConflict: true},
		{name: "concurrent-409", completeStatus: 409, wantConflict: true},
		{name: "abort-failure-preserves-conflict", completeStatus: 412, abortStatus: 503, wantConflict: true},
		{name: "part-failure", partStatus: 500},
		{name: "cancel-part", cancelPart: true},
		{name: "missing-completion-etag", complete: `<CompleteMultipartUploadResult/>`},
		{name: "malformed-completion", complete: `not XML`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var mu sync.Mutex
			aborts, parts, completions := 0, 0, 0
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				q := r.URL.Query()
				if r.URL.Path != "/fixture-bucket/a//literal%2F.bin" {
					t.Errorf("object path changed %q", r.URL.Path)
				}
				if !strings.HasPrefix(q.Get("X-Amz-Credential"), "AKIAFIXTUREONLY/") || !strings.HasSuffix(q.Get("X-Amz-Credential"), "/eu-west-1/s3/aws4_request") || q.Get("X-Amz-Security-Token") != "fixture-token" {
					t.Error("region/credentials changed")
				}
				w.Header().Set("Content-Type", "application/xml")
				switch {
				case r.Method == "POST" && q.Has("uploads"):
					fmt.Fprint(w, `<InitiateMultipartUploadResult><UploadId>only-this-owned-id</UploadId></InitiateMultipartUploadResult>`)
				case r.Method == "PUT" && q.Get("partNumber") != "":
					parts++
					if tc.cancelPart {
						cancel()
						return
					}
					if q.Get("uploadId") != "only-this-owned-id" {
						t.Error("part uses wrong upload owner")
					}
					if _, e := io.Copy(io.Discard, r.Body); e != nil {
						t.Error(e)
					}
					if tc.partStatus != 0 {
						w.WriteHeader(tc.partStatus)
						return
					}
					w.Header().Set("ETag", `"part"`)
				case r.Method == "POST" && q.Get("uploadId") != "":
					completions++
					if r.Header.Get("If-None-Match") != "*" || !strings.Contains(q.Get("X-Amz-SignedHeaders"), "if-none-match") {
						t.Error("unconditional/unsigned completion")
					}
					if _, e := io.Copy(io.Discard, r.Body); e != nil {
						t.Error(e)
					}
					if tc.completeStatus != 0 {
						w.WriteHeader(tc.completeStatus)
					}
					fmt.Fprint(w, tc.complete)
				case r.Method == "DELETE":
					if q.Get("uploadId") != "only-this-owned-id" {
						t.Error("aborted someone else's multipart upload")
					}
					aborts++
					if tc.abortStatus != 0 {
						w.WriteHeader(tc.abortStatus)
						return
					}
					w.WriteHeader(204)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(400)
				}
			}))
			s, user, secret, _ := serviceFixture(t)
			defer func() { s.Close(); peer.Close() }()
			ref := "private-create-only"
			if e := secret.Put(ref, `{"secret_access_key":"fixture-only-key","session_token":"fixture-token"}`); e != nil {
				t.Fatal(e)
			}
			params, _ := json.Marshal(map[string]string{"access_key_id": "AKIAFIXTUREONLY", "endpoint_url": peer.URL})
			row, e := s.Repo.Create(context.Background(), NewAccount{Name: "S3 direct fixture", AuthMode: "access_keys", Region: "eu-west-1", Params: params, SecretRef: &ref, Environment: connectionsrepo.Dev, CreatedBy: &user.ID})
			if e != nil {
				t.Fatal(e)
			}
			file, e := os.Create(filepath.Join(t.TempDir(), "existing-export"))
			if e != nil {
				t.Fatal(e)
			}
			defer file.Close()
			const length = 6 * 1024 * 1024
			if e = file.Truncate(length); e != nil {
				t.Fatal(e)
			}
			sent, e := s.UploadS3CreateOnly(ctx, row, "fixture-bucket", "a//literal%2F.bin", file, length, nil, nil, true)
			mu.Lock()
			defer mu.Unlock()
			if tc.success {
				if e != nil || sent != length || aborts != 0 || parts != 2 || completions != 1 {
					t.Fatal(sent, e, aborts, parts, completions)
				}
			} else {
				if e == nil || aborts != 1 {
					t.Fatal("failure hidden or owned multipart not joined/aborted", e, aborts)
				}
				if tc.abortStatus != 0 && (sent != 0 || !strings.Contains(e.Error(), "S3 multipart abort failed; remote cleanup is unconfirmed") || !strings.Contains(e.Error(), "HTTP 503")) {
					t.Fatal("failed abort was hidden or publication falsely reported", sent, e)
				}
				if tc.wantConflict {
					var typed core.Error
					if !errors.As(e, &typed) || typed.Kind != core.Conflict {
						t.Fatal("conditional failure lost", e)
					}
				}
			}
		})
	}
}

func TestS3CreateOnlyPartLimits(t *testing.T) {
	for _, length := range []uint64{0, 1, s3MinimumPart, s3MinimumPart + 1, s3MinimumPart * 10000, s3MinimumPart*10000 + 1, s3MaximumObject} {
		size, e := s3CreateOnlyPartSize(length)
		if e != nil || size < s3MinimumPart || size > s3MaximumPart || (length+size-1)/size > 10000 {
			t.Fatal("unsafe part bounds", length, size, e)
		}
	}
	for _, length := range []uint64{s3MaximumObject + 1, ^uint64(0)} {
		if _, e := s3CreateOnlyPartSize(length); e == nil {
			t.Fatal("oversized upload accepted", length)
		}
	}
}
