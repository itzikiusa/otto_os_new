package clickhousetransfer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/aws"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/dbdrivers/clickhouse"
	"otto/internal/events"
	"otto/internal/netguard"
	"otto/internal/pty"
	"otto/internal/secrets"
	"otto/internal/sessionmodel"
)

func accountFixture(t *testing.T) (*Service, string, string, string) {
	t.Helper()
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("presigning unexpectedly contacted endpoint") }))
	t.Cleanup(peer.Close)
	s, _, _, root, denied := actualTransferService(t, peer.URL)
	account := attachAWS(t, s, root, peer.URL+"/escaped%2Fprefix?tenant=one", nil, nil)
	return s, account, root, denied
}

func attachAWS(t *testing.T, s *Service, root, endpoint string, binary func() (string, error), env []string) string {
	t.Helper()
	home := t.TempDir()
	if binary == nil {
		binary = func() (string, error) { return "", errors.New("private fixture must not run AWS CLI") }
	}
	secretStore := secrets.NewFileStore(filepath.Join(home, "secrets"))
	ref := "opaque-test-reference"
	if e := secretStore.Put(ref, `{"secret_access_key":"fixture-only-private-key","session_token":"fixture-only-session-token"}`); e != nil {
		t.Fatal(e)
	}
	bus, e := events.NewBus(16)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	awsSvc, e := aws.NewService(aws.Options{Home: home, DataDir: filepath.Join(home, "data"), Store: s.store, Secrets: secretStore, Events: bus, Binary: binary, Runner: aws.NewRunner(env), SpawnCommand: func(context.Context, string, string, string, pty.CommandSpec, string, json.RawMessage) (sessionmodel.Session, error) {
		return sessionmodel.Session{}, errors.New("fixture must not spawn sessions")
	}})
	if e != nil {
		t.Fatal(e)
	}
	s.aws = awsSvc
	t.Cleanup(awsSvc.Close)
	params, _ := json.Marshal(map[string]any{"access_key_id": "AKIAFIXTUREONLY", "endpoint_url": endpoint})
	row, e := awsSvc.Repo.Create(context.Background(), aws.NewAccount{Name: "private object peer", AuthMode: "access_keys", Region: "us-east-1", Params: params, SecretRef: &ref, Environment: connectionsrepo.Dev, CreatedBy: &root})
	if e != nil {
		t.Fatal(e)
	}
	return row.ID
}
func TestAccountPresignReusesRealSecretsAndSignerWithBucketPermissions(t *testing.T) {
	s, account, root, denied := accountFixture(t)
	ctx := auth.WithRequestCredential(context.Background(), auth.RequestCredential{})
	options := aws.S3PresignOptions{Method: "PUT", Bucket: "fixture-bucket", Key: "a//../literal%2F.bin", ExpiresIn: 600, PathStyle: true, Headers: map[string]string{"content-length": "4", "content-type": "application/octet-stream"}}
	signed, e := s.PresignURL(ctx, root, account, options)
	if e != nil {
		t.Fatal(e)
	}
	u, e := url.Parse(signed.URL)
	if e != nil || !strings.HasSuffix(u.EscapedPath(), "/fixture-bucket/a//../literal%252F.bin") || u.Query().Get("tenant") != "one" || u.Query().Get("X-Amz-Security-Token") != "fixture-only-session-token" || signed.Method != "PUT" || signed.Headers["content-length"] != "4" {
		t.Fatal("actual AWS signer metadata not retained")
	}
	if _, e = s.PresignURL(ctx, denied, account, options); e == nil {
		t.Fatal("ungranted actor minted PUT URL")
	}
	_, e = s.store.Writer.Exec("UPDATE users SET disabled=1 WHERE id=?", root)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.PresignURL(ctx, root, account, options); e == nil {
		t.Fatal("disabled root minted URL")
	}
}
func TestAccountReadGrantDoesNotMintWriteURL(t *testing.T) {
	s, account, root, reader := accountFixture(t)
	ctx := context.Background()
	for _, feature := range []string{"aws", "aws_s3"} {
		if _, e := s.store.Writer.Exec("INSERT INTO user_feature_grants(user_id,feature,capability)VALUES(?,?,'view')", reader, feature); e != nil {
			t.Fatal(e)
		}
	}
	repo := access.NewResourceAccessRepo(s.store)
	policy, e := repo.GetPolicy(ctx, access.AWSAccount, account)
	if e != nil {
		t.Fatal(e)
	}
	buckets := []string{"bucket:fixture-bucket"}
	policy.Mode = access.Enforced
	policy.Rules = []access.AccessRule{{ID: "discover", SubjectKind: access.SubjectUser, SubjectID: reader, Effect: access.Allow, Operations: []string{"discover"}}, {ID: "read", SubjectKind: access.SubjectUser, SubjectID: reader, Effect: access.Allow, Operations: []string{"s3_read"}, Children: &buckets}}
	if _, e = repo.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: root}); e != nil {
		t.Fatal(e)
	}
	opts := aws.S3PresignOptions{Method: "GET", Bucket: "fixture-bucket", Key: "a", PathStyle: true, ExpiresIn: 60}
	if _, e = s.PresignURL(ctx, reader, account, opts); e != nil {
		t.Fatal(e)
	}
	opts.Method = "PUT"
	_, e = s.PresignURL(ctx, reader, account, opts)
	var typed core.Error
	if !errors.As(e, &typed) || typed.Kind != core.Forbidden {
		t.Fatalf("read-only actor PUT was not forbidden: %v", e)
	}
}

func TestAccountImportDefersCredentialsUntilDBAuthorization(t *testing.T) {
	s, account, root, _ := accountFixture(t)
	row, e := s.aws.Repo.Get(context.Background(), account)
	if e != nil {
		t.Fatal(e)
	}
	if row.SecretRef == nil {
		t.Fatal("fixture missing opaque reference")
	} // Make any premature credential lookup fail with a different error.
	_, e = s.store.Writer.Exec("UPDATE aws_accounts SET secret_ref='missing-private-fixture-reference' WHERE id=?", account)
	if e != nil {
		t.Fatal(e)
	}
	_, e = s.ImportS3(context.Background(), "missing-database-connection", root, clickhouse.RawImportRequest{Database: "default", Table: "target", Options: clickhouse.RawOptions{Format: "RowBinary"}}, S3Object{AccountID: account, Bucket: "fixture-bucket", Key: "input.bin", PathStyle: true}, false)
	var typed core.Error
	if !errors.As(e, &typed) || typed.Kind != core.NotFound {
		t.Fatalf("source credentials resolved before DB gate: %v", e)
	}
}

func TestS3AuthorizationRevocationIsErrorNotSuccessfulPrefixEOF(t *testing.T) {
	s, account, root, _ := accountFixture(t)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte{7})
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer peer.Close()
	row, e := s.aws.Repo.Get(context.Background(), account)
	if e != nil {
		t.Fatal(e)
	}
	var params map[string]any
	if e = json.Unmarshal(row.Params, &params); e != nil {
		t.Fatal(e)
	}
	params["endpoint_url"] = peer.URL
	raw, _ := json.Marshal(params)
	if _, e = s.store.Writer.Exec("UPDATE aws_accounts SET params_json=? WHERE id=?", string(raw), account); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	body, e := s.openS3(ctx, root, S3Object{AccountID: account, Bucket: "fixture-bucket", Key: "part.bin", PathStyle: true})
	if e != nil {
		t.Fatal(e)
	}
	defer body.Close()
	var one [1]byte
	if n, e := body.Read(one[:]); n != 1 || e != nil || one[0] != 7 {
		t.Fatalf("source prefix n=%d e=%v", n, e)
	}
	if _, e = s.store.Writer.Exec("UPDATE users SET disabled=1 WHERE id=?", root); e != nil {
		t.Fatal(e)
	}
	if _, e = body.Read(one[:]); e == nil || errors.Is(e, io.EOF) {
		t.Fatalf("revocation accepted as successful prefix EOF: %v", e)
	}
}

func TestExportS3ActualSignedPUTAndExplicitCLIUpload(t *testing.T) {
	for _, mode := range []S3UploadMode{S3PresignedPUT, S3CLIManaged} {
		t.Run(string(mode), func(t *testing.T) {
			payload := []byte{0xff, 0, 1, 2}
			source := framedPeer(t, payload, false)
			defer source.Close()
			svc, _, conn, user, _ := actualTransferService(t, source.URL)
			defer svc.Close()
			var puts atomic.Int32
			var initiated, completed atomic.Int32
			home := t.TempDir()
			uploaded := filepath.Join(home, "uploaded")
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				if r.URL.Path != "/fixture-bucket/raw.bin" {
					t.Error("actual object path lost")
				}
				if mode == S3PresignedPUT {
					if q.Get("X-Amz-Security-Token") != "fixture-only-session-token" {
						t.Error("actual presigned token lost")
					}
				} else if r.Header.Get("X-Fixture-Session-Token") != "fixture-only-session-token" {
					t.Error("managed CLI session token environment lost")
				}
				if r.Method == http.MethodPost && q.Has("uploads") {
					initiated.Add(1)
					fmt.Fprint(w, `<InitiateMultipartUploadResult><UploadId>owned-export</UploadId></InitiateMultipartUploadResult>`)
					return
				}
				if r.Method == http.MethodPost && q.Get("uploadId") != "" {
					if q.Get("uploadId") != "owned-export" || r.Header.Get("If-None-Match") != "" {
						t.Error("overwrite completion changed owner/condition")
					}
					raw, e := io.ReadAll(r.Body)
					if e != nil || !strings.Contains(string(raw), "fixture-etag") {
						t.Error("completion omitted actual part", e)
					}
					completed.Add(1)
					fmt.Fprint(w, `<CompleteMultipartUploadResult><ETag>"fixture-object"</ETag></CompleteMultipartUploadResult>`)
					return
				}
				puts.Add(1)
				raw, _ := io.ReadAll(r.Body)
				if r.Method != "PUT" || string(raw) != string(payload) || r.ContentLength != 4 {
					t.Error("actual signed upload bytes/length/method/token lost")
				}
				if mode == S3CLIManaged {
					if q.Get("uploadId") != "owned-export" || q.Get("partNumber") != "1" {
						t.Error("managed upload part owner lost")
					}
					if e := os.WriteFile(uploaded, raw, 0600); e != nil {
						t.Error(e)
					}
				} else if q.Get("uploadId") != "" {
					t.Error("presigned PUT unexpectedly multipart")
				}
				w.Header().Set("ETag", `"fixture-etag"`)
			}))
			defer endpoint.Close()
			called := filepath.Join(home, "cli-called")
			binary := filepath.Join(home, "private-aws")
			script := sourceS3CLIProxyScript + `
printf x >> "$OTTO_TEST_CALLED"
case "$1 $2" in
 's3 cp') /bin/cat > "$OTTO_TEST_UPLOADED";;
 's3api head-object') printf '{"ContentLength":4}';;
 *) exit 27;;
esac
`
			if e := os.WriteFile(binary, []byte(script), 0700); e != nil {
				t.Fatal(e)
			}
			account := attachAWS(t, svc, user, endpoint.URL, func() (string, error) { return binary, nil }, []string{"HOME=" + home, "PATH=/usr/bin:/bin", "OTTO_TEST_UPLOADED=" + uploaded, "OTTO_TEST_CALLED=" + called})
			_, out, e := svc.ExportS3(context.Background(), conn, user, clickhouse.RawExportRequest{Database: "default", Statement: "SELECT toUInt32(33620223)", Options: clickhouse.RawOptions{Format: "RowBinary"}}, S3Destination{S3Object: S3Object{AccountID: account, Bucket: "fixture-bucket", Key: "raw.bin", PathStyle: true, ExpiresIn: 60}, Mode: mode, Overwrite: true})
			if e != nil || out.Bytes != 4 || out.Mode != mode {
				t.Fatalf("export result %+v error %v", out, e)
			}
			if mode == S3PresignedPUT {
				if puts.Load() != 1 {
					t.Fatal("signed PUT missing")
				}
				if _, e := os.Stat(called); !os.IsNotExist(e) {
					t.Fatal("presigned mode invoked CLI")
				}
			} else {
				raw, e := os.ReadFile(uploaded)
				if e != nil || string(raw) != string(payload) || puts.Load() != 1 || initiated.Load() != 1 || completed.Load() != 1 {
					t.Fatalf("managed exact artifact %x err=%v puts=%d", raw, e, puts.Load())
				}
			}
			if _, e := os.Stat(called); !os.IsNotExist(e) {
				t.Fatal("upload unexpectedly invoked high-level CLI", e)
			}
			_, _, e = svc.ExportS3(context.Background(), conn, user, clickhouse.RawExportRequest{Database: "default", Statement: "SELECT toUInt32(33620223)", Options: clickhouse.RawOptions{Format: "RowBinary"}}, S3Destination{S3Object: S3Object{AccountID: account, Bucket: "fixture-bucket", Key: "raw.bin", PathStyle: true, ExpiresIn: 60}, Mode: mode})
			var typed core.Error
			if !errors.As(e, &typed) || typed.Kind != core.Conflict {
				t.Fatalf("existing object overwrite refusal missing: %v", e)
			}
		})
	}
}

func TestCLIS3SourceCompletionAndBudgetUseActualService(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(map[bool]string{false: "completed", true: "prefix-then-exit23"}[failed], func(t *testing.T) {
			dbPeer := framedPeer(t, nil, false)
			defer dbPeer.Close()
			s, _, conn, user, _ := actualTransferService(t, dbPeer.URL)
			defer s.Close()
			home := t.TempDir()
			payload := filepath.Join(home, "payload")
			binary := filepath.Join(home, "aws-private")
			if e := os.WriteFile(payload, []byte{0xff, 0, 1, 2}, 0600); e != nil {
				t.Fatal(e)
			}
			script := `#!/bin/sh
case "$1 $2" in
 's3api head-object') printf '{"ContentLength":4}';;
 's3 cp') /bin/cat "$OTTO_TEST_PAYLOAD"; exit "$OTTO_TEST_EXIT";;
 *) exit 27;;
esac
`
			if e := os.WriteFile(binary, []byte(script), 0700); e != nil {
				t.Fatal(e)
			}
			exit := "0"
			if failed {
				exit = "23"
			}
			account := attachAWS(t, s, user, "http://127.0.0.1:1", func() (string, error) { return binary, nil }, []string{"HOME=" + home, "PATH=/usr/bin:/bin", "OTTO_TEST_PAYLOAD=" + payload, "OTTO_TEST_EXIT=" + exit})
			req := clickhouse.RawImportRequest{Database: "default", Table: "fixture", Options: clickhouse.RawOptions{Format: "RowBinary"}}
			source := S3Source{S3Object: S3Object{AccountID: account, Bucket: "fixture-bucket", Key: "raw.bin"}, Mode: S3CLIDownload, MaxBytes: 4}
			result, e := s.ImportS3Source(context.Background(), conn, user, req, source, true)
			if failed {
				if e == nil || result.Completion != "" {
					t.Fatalf("CLI failed prefix accepted as complete: %+v %v", result, e)
				}
			} else if e != nil || result.Bytes == nil || *result.Bytes != 4 {
				t.Fatalf("complete CLI source %+v %v", result, e)
			}
			source.MaxBytes = 3
			_, e = s.ImportS3Source(context.Background(), conn, user, req, source, true)
			if e == nil {
				t.Fatal("CLI source accepted object larger than explicit byte budget")
			}
		})
	}
}

func TestPresignedSourceBudgetFailsInsteadOfSuccessfulPrefixEOF(t *testing.T) {
	dbPeer := framedPeer(t, nil, false)
	defer dbPeer.Close()
	s, _, _, user, _ := actualTransferService(t, dbPeer.URL)
	defer s.Close()
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		_, _ = w.Write([]byte{0xff, 0, 1, 2, 3, 4})
	}))
	defer peer.Close()
	account := attachAWS(t, s, user, peer.URL, nil, nil)
	body, e := s.openS3Source(context.Background(), user, S3Source{S3Object: S3Object{AccountID: account, Bucket: "fixture-bucket", Key: "raw.bin", PathStyle: true, ExpiresIn: 60}, Mode: S3PresignedGET, MaxBytes: 4})
	if e != nil {
		t.Fatal(e)
	}
	defer body.Close()
	raw, e := io.ReadAll(body)
	var typed core.Error
	if !errors.As(e, &typed) || typed.Kind != core.PayloadTooLarge || len(raw) != 4 {
		t.Fatalf("oversized source became successful/truncated artifact: %x %v", raw, e)
	}
}

func TestConvenienceImportsUseConfiguredArtifactBudget(t *testing.T) {
	for _, accountBacked := range []bool{false, true} {
		t.Run(map[bool]string{false: "supplied-url", true: "account-presigned"}[accountBacked], func(t *testing.T) {
			dbPeer := framedPeer(t, nil, false)
			defer dbPeer.Close()
			s, _, conn, user, _ := actualTransferService(t, dbPeer.URL)
			defer s.Close()
			s.spools.maximum = 4
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(200)
				w.(http.Flusher).Flush()
				_, _ = w.Write([]byte{0xff, 0, 1, 2, 3, 4})
			}))
			defer peer.Close()
			req := clickhouse.RawImportRequest{Database: "default", Table: "fixture", Options: clickhouse.RawOptions{Format: "RowBinary"}}
			var result clickhouse.RawResult
			var e error
			if accountBacked {
				account := attachAWS(t, s, user, peer.URL, nil, nil)
				result, e = s.ImportS3(context.Background(), conn, user, req, S3Object{AccountID: account, Bucket: "fixture-bucket", Key: "raw.bin", PathStyle: true, ExpiresIn: 60}, true)
			} else {
				result, e = s.ImportURL(context.Background(), conn, user, req, aws.S3SignedURL{Method: "GET", URL: peer.URL}, true)
			}
			if e == nil || result.Completion != "" {
				t.Fatalf("configured4-byte limit accepted6-byte source: %+v %v", result, e)
			}
		})
	}
}

func TestAccountAuthorizedPrivateOriginNeverEnablesSuppliedURLBypass(t *testing.T) {
	payload := []byte{0xff, 0, 1, 2}
	dbPeer := framedPeer(t, payload, false)
	defer dbPeer.Close()
	base, _, conn, user, denied := actualTransferService(t, dbPeer.URL)
	defer base.Close()
	var gets, puts atomic.Int32
	objectPeer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("X-Amz-Security-Token") != "fixture-only-session-token" || !strings.HasSuffix(r.URL.EscapedPath(), "/fixture-bucket/a//../literal%252F.bin") {
			t.Error("generated account signature/path changed")
		}
		if r.Method == "GET" {
			gets.Add(1)
			_, _ = w.Write(payload)
			return
		}
		if r.Method == "PUT" {
			puts.Add(1)
			raw, _ := io.ReadAll(r.Body)
			if string(raw) != string(payload) || r.ContentLength != 4 {
				t.Error("private account PUT artifact changed")
			}
			return
		}
		t.Errorf("unexpected account method %s", r.Method)
	}))
	defer objectPeer.Close()
	account := attachAWS(t, base, user, objectPeer.URL+"/escaped%2Fprefix?tenant=one", nil, nil)
	publicClient := netguard.NewClient()
	publicClient.Timeout = 2 * time.Second
	defer publicClient.CloseIdleConnections()
	public, e := NewURLTransport(publicClient)
	if e != nil {
		t.Fatal(e)
	}
	private, e := NewURLTransport(&http.Client{Timeout: 2 * time.Second})
	if e != nil {
		t.Fatal(e)
	}
	s, e := New(Options{Database: base.db, AWS: base.aws, Store: base.store, URLs: public, AccountURLs: private, Spools: base.spools})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	object := S3Object{AccountID: account, Bucket: "fixture-bucket", Key: "a//../literal%2F.bin", PathStyle: true, ExpiresIn: 60}
	body, e := s.openS3(context.Background(), user, object)
	if e != nil {
		t.Fatalf("authorized configured private origin blocked: %v", e)
	}
	raw, e := io.ReadAll(body)
	_ = body.Close()
	if e != nil || string(raw) != string(payload) || gets.Load() != 1 {
		t.Fatalf("actual account GET %x %v calls%d", raw, e, gets.Load())
	}
	if body, e := s.openS3(context.Background(), denied, object); e == nil {
		_ = body.Close()
		t.Fatal("ungranted actor reached private account endpoint")
	}
	if gets.Load() != 1 {
		t.Fatal("denial performed private GET")
	}
	signed, e := s.PresignURL(context.Background(), user, account, object.presign("GET"))
	if e != nil {
		t.Fatal(e)
	}
	_, e = s.ImportURL(context.Background(), conn, user, clickhouse.RawImportRequest{Database: "default", Table: "fixture", Options: clickhouse.RawOptions{Format: "RowBinary"}}, signed, true)
	if e == nil || gets.Load() != 1 {
		t.Fatalf("supplied signed URL selected account bypass: error%v gets%d", e, gets.Load())
	}
	result, uploaded, e := s.ExportS3(context.Background(), conn, user, clickhouse.RawExportRequest{Database: "default", Statement: "SELECT toUInt32(33620223)", Options: clickhouse.RawOptions{Format: "RowBinary"}}, S3Destination{S3Object: object, Mode: S3PresignedPUT, Overwrite: true})
	if e != nil || puts.Load() != 1 || uploaded.Bytes != 4 || result.Completion == "" {
		t.Fatalf("authorized configured private PUT blocked: %+v %+v %v calls%d", result, uploaded, e, puts.Load())
	}
}

func TestActualAccountZeroExpiryPreservesOneHourDefault(t *testing.T) {
	s, account, user, _ := accountFixture(t)
	defer s.Close()
	signed, e := s.PresignURL(context.Background(), user, account, aws.S3PresignOptions{Method: "GET", Bucket: "fixture-bucket", Key: "raw.bin", PathStyle: true, ExpiresIn: 0})
	if e != nil {
		t.Fatal(e)
	}
	parsed, e := url.Parse(signed.URL)
	if e != nil || parsed.Query().Get("X-Amz-Expires") != "3600" {
		t.Fatal("actual account service zero-expiry default changed")
	}
}

const sourceS3CLIProxyScript = `#!/bin/sh
# A finite owned fake AWS CLI: S3API data reaches only the per-test loopback peer.
# Fixture JSON envelopes are not an official-CLI/SigV4 interoperability claim.
operation="$1 $2"
case "$operation" in
 'configure set')
  [ "$3" = s3.addressing_style ] && [ -f "$AWS_CONFIG_FILE" ] || exit 28
  [ "$5" = "--profile=${AWS_PROFILE:-${AWS_DEFAULT_PROFILE:-default}}" ] || exit 28
  printf '# private fixture addressing=%s\n' "$4" >> "$AWS_CONFIG_FILE" || exit 28
  exit 0;;
 's3api create-multipart-upload'|'s3api upload-part'|'s3api complete-multipart-upload'|'s3api abort-multipart-upload'|'s3api put-object')
  bucket= key= upload= number= body= manifest= length= condition=
  shift 2
  while [ "$#" -gt 0 ];do
   case "$1" in
    --bucket=*) bucket=${1#--bucket=};;
    --key=*) key=${1#--key=};;
    --upload-id=*) upload=${1#--upload-id=};;
    --part-number) shift;number=$1;;
    --body) shift;body=$1;;
    --multipart-upload) shift;manifest=${1#file://};;
    --content-length) shift;length=$1;;
    --if-none-match) shift;condition=$1;;
    --output) shift;[ "$1" = json ] || exit 28;;
    --content-type=*|--checksum-algorithm=*|--checksum-type=*|--profile=*) :;;
    *) exit 28;;
   esac
   shift
  done
  case "$AWS_ENDPOINT_URL" in http://127.0.0.1:*) :;;*) exit 29;;esac
  target="$AWS_ENDPOINT_URL/$bucket/$key"
  printf '%s\n' "$operation|$upload|$body|$manifest|$AWS_CONFIG_FILE" >> "$(dirname "$0")/s3api-paths"
  case "$operation" in
   's3api create-multipart-upload')
    /usr/bin/curl --silent --show-error --fail --max-time 4 --noproxy '*' -H "X-Fixture-Profile: ${AWS_PROFILE:-$AWS_DEFAULT_PROFILE}" -H "X-Fixture-Config: $AWS_CONFIG_FILE" -H "X-Fixture-CA-Bundle: $AWS_CA_BUNDLE" -H "X-Fixture-Proxy: $HTTPS_PROXY" -H "X-Fixture-Access-Key-ID: $AWS_ACCESS_KEY_ID" -H "X-Fixture-Session-Token: $AWS_SESSION_TOKEN" -X POST "$target?uploads" >/dev/null || exit $?
    printf '{"UploadId":"owned-export"}';;
   's3api upload-part')
    [ -f "$body" ] || exit 28
    /usr/bin/curl --silent --show-error --fail --max-time 4 --noproxy '*' -H "X-Fixture-Profile: ${AWS_PROFILE:-$AWS_DEFAULT_PROFILE}" -H "X-Fixture-Config: $AWS_CONFIG_FILE" -H "X-Fixture-CA-Bundle: $AWS_CA_BUNDLE" -H "X-Fixture-Proxy: $HTTPS_PROXY" -H "X-Fixture-Access-Key-ID: $AWS_ACCESS_KEY_ID" -H "X-Fixture-Session-Token: $AWS_SESSION_TOKEN" -H "Content-Length: $length" --upload-file "$body" "$target?partNumber=$number&uploadId=$upload" >/dev/null || exit $?
    printf '{"ETag":"fixture-etag"}';;
   's3api complete-multipart-upload')
    [ -f "$manifest" ] && [ -z "$condition" ] || exit 28
    /usr/bin/curl --silent --show-error --fail --max-time 4 --noproxy '*' -H "X-Fixture-Profile: ${AWS_PROFILE:-$AWS_DEFAULT_PROFILE}" -H "X-Fixture-Config: $AWS_CONFIG_FILE" -H "X-Fixture-CA-Bundle: $AWS_CA_BUNDLE" -H "X-Fixture-Proxy: $HTTPS_PROXY" -H "X-Fixture-Access-Key-ID: $AWS_ACCESS_KEY_ID" -H "X-Fixture-Session-Token: $AWS_SESSION_TOKEN" -X POST --data-binary "@$manifest" "$target?uploadId=$upload" >/dev/null || exit $?
    printf '{"ETag":"owned-object"}';;
   's3api put-object')
    [ -f "$body" ] || exit 28
    /usr/bin/curl --silent --show-error --fail --max-time 4 --noproxy '*' -H "Content-Length: $length" --upload-file "$body" "$target" >/dev/null || exit $?
    printf '{"ETag":"owned-object"}';;
   's3api abort-multipart-upload')
    /usr/bin/curl --silent --show-error --fail --max-time 4 --noproxy '*' -H "X-Fixture-Profile: ${AWS_PROFILE:-$AWS_DEFAULT_PROFILE}" -H "X-Fixture-Config: $AWS_CONFIG_FILE" -H "X-Fixture-CA-Bundle: $AWS_CA_BUNDLE" -H "X-Fixture-Proxy: $HTTPS_PROXY" -H "X-Fixture-Access-Key-ID: $AWS_ACCESS_KEY_ID" -H "X-Fixture-Session-Token: $AWS_SESSION_TOKEN" -X DELETE "$target?uploadId=$upload" >/dev/null || exit $?
    # Official abort often has no stdout. This fixture deliberately exercises it.
    ;;
   *) exit 28;;
  esac
  exit 0;;
esac
`
