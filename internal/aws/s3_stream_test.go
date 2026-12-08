package aws

import (
	"context"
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
)

func TestSourceS3CappedChildStreamStopsAndReaps(t *testing.T) {
	cmd := exec.Command("/bin/sh", "-c", "head -c 300000 /dev/zero")
	stdout, e := cmd.StdoutPipe()
	if e != nil {
		t.Fatal(e)
	}
	if e = cmd.Start(); e != nil {
		t.Fatal(e)
	}
	body := newCappedChildBody(cmd, stdout, 200000, func() {})
	got, e := io.ReadAll(body)
	if e == nil || !strings.Contains(e.Error(), "object grew past the 200000-byte cap") || len(got) > 200000 {
		t.Fatal(len(got), e)
	}
	if e := body.Close(); e != nil {
		t.Fatal(e)
	}
	if cmd.ProcessState == nil {
		t.Fatal("child not reaped")
	}
}
func TestSourceS3RealDownloadAndUploadExactLength(t *testing.T) {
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
	marker := filepath.Join(filepath.Dir(bin), "uploaded")
	script := sourceS3CLIProxyScript + `
case "$1 $2" in
 "s3api head-object") printf '{"ContentLength":5,"ContentType":"text/plain"}' ;;
 "s3 cp") if [ "$3" = - ];then printf 'upload must use owned HTTP multipart\n' >&2;exit 27;else printf hello;fi ;;
esac
`
	if e := os.WriteFile(bin, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	row = sourceS3OwnedMultipartPeer(t, row, filepath.Dir(bin), "a.txt")
	download, e := s.DownloadS3(ctx, row, "private-bucket", "a.txt", nil, false)
	if e != nil {
		t.Fatal(e)
	}
	got, e := io.ReadAll(download.Body)
	download.Body.Close()
	if e != nil || string(got) != "hello" || download.Head.Size != 5 {
		t.Fatal(string(got), e)
	}
	n, e := s.UploadS3Stream(ctx, row, "private-bucket", "a.txt", io.NopCloser(strings.NewReader("hello")), 5, nil, nil)
	if e != nil || n != 5 {
		t.Fatal(n, e)
	}
	bytes, e := os.ReadFile(marker)
	if e != nil || string(bytes) != "hello" {
		t.Fatal(string(bytes), e)
	}
	if _, e := s.UploadS3Stream(ctx, row, "private-bucket", "a.txt", io.NopCloser(strings.NewReader("short")), 10, nil, nil); e == nil || !strings.Contains(e.Error(), "received 5 of 10") {
		t.Fatal(e)
	}
	if _, e := s.UploadS3Stream(ctx, row, "private-bucket", "a.txt", io.NopCloser(strings.NewReader("long")), 3, nil, nil); e == nil || !strings.Contains(e.Error(), "longer than its Content-Length") {
		t.Fatal(e)
	}
	deadline := time.Now().Add(time.Second)
	for s.cleanupLive.Load() > 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if s.cleanupLive.Load() != 0 {
		t.Fatal("cleanup workers did not finish")
	}
}
func TestSourceS3InterruptedUploadAbortsOnlyNewExactKey(t *testing.T) {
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
	dir := filepath.Dir(bin)
	script := sourceS3CLIProxyScript + `
case "$1 $2" in
 "s3 cp") cat > "$(dirname "$0")/incomplete";printf committed > "$(dirname "$0")/committed" ;;
 "s3api list-multipart-uploads") printf '{"Uploads":[{"Key":"exact.txt","UploadId":"new","Initiated":"2099-01-01T00:00:00Z"},{"Key":"exact.txt","UploadId":"old","Initiated":"2000-01-01T00:00:00Z"},{"Key":"exact.txt-other","UploadId":"other","Initiated":"2099-01-01T00:00:00Z"}]}' ;;
 "s3api abort-multipart-upload") printf '%s\n' "$@" > "$(dirname "$0")/abort-argv" ;;
esac
`
	if e := os.WriteFile(bin, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	row = sourceS3OwnedMultipartPeer(t, row, dir, "exact.txt")
	if _, e := s.UploadS3Stream(ctx, row, "private-bucket", "exact.txt", io.NopCloser(strings.NewReader("short")), 10, nil, nil); e == nil {
		t.Fatal("truncation succeeded")
	}
	deadline := time.Now().Add(time.Second)
	for s.cleanupLive.Load() > 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	argv, e := os.ReadFile(filepath.Join(dir, "abort-argv"))
	if e != nil || !strings.Contains(string(argv), "--upload-id\nnew\n") || strings.Contains(string(argv), "\nother\n") || strings.Contains(string(argv), "\nold\n") {
		t.Fatal(string(argv), e)
	}
	if _, e := os.Stat(filepath.Join(dir, "committed")); !os.IsNotExist(e) {
		t.Fatal("incomplete body reached commit", e)
	}
}

func TestS3TransferReportsLateCLIExit(t *testing.T) {
	s, root, _, _ := serviceFixture(t)
	ctx := context.Background()
	a, err := s.Create(ctx, root.ID, UpsertAccountRequest{Name: ptr("keys"), AuthMode: ptr(AccessKeys), AccessKeyID: ptr("A"), SecretAccessKey: ptr("private")})
	if err != nil {
		t.Fatal(err)
	}
	row, err := s.Repo.Get(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	bin, _ := s.binary()
	if err = os.WriteFile(bin, []byte("#!/bin/sh\ncase \"$1 $2\" in\n 's3api head-object') printf '{\"ContentLength\":5}';;\n 's3 cp') printf hello; printf 'transfer failed after bytes\\n' >&2; exit 23;;\nesac\n"), 0700); err != nil {
		t.Fatal(err)
	}
	stream, err := s.DownloadS3Transfer(ctx, row, "private-bucket", "a", nil, 100)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(stream.Body)
	_ = stream.Body.Close()
	if string(raw) != "hello" || err == nil || !strings.Contains(err.Error(), "transfer failed after bytes") {
		t.Fatal(string(raw), err)
	}
	if _, err = s.DownloadS3Transfer(ctx, row, "private-bucket", "a", nil, 0); err == nil {
		t.Fatal("unbounded transfer allowed")
	}
	// The frozen console behavior is separate from this stronger transfer seam.
	console, err := s.DownloadS3(ctx, row, "private-bucket", "a", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	raw, err = io.ReadAll(console.Body)
	_ = console.Body.Close()
	if string(raw) != "hello" || err != nil {
		t.Fatal(string(raw), err)
	}
}

// The peer owns no cloud account: an owned fake CLI forwards actual part bytes and
// terminates only at this per-test loopback endpoint. Marker files retain the
// original byte/commit/abort assertions while observing real multipart requests.
func sourceS3OwnedMultipartPeer(t *testing.T, row AccountRow, dir, key string) AccountRow {
	t.Helper()
	var mu sync.Mutex
	var payload []byte
	initiated, completed, aborted := 0, 0, 0
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path != "/private-bucket/"+key {
			t.Errorf("multipart object path changed %q", r.URL.Path)
			w.WriteHeader(400)
			return
		}
		if r.Header.Get("X-Fixture-Access-Key-ID") != "A" {
			t.Error("owned CLI lost account credential environment")
		}
		q := r.URL.Query()
		w.Header().Set("Content-Type", "application/xml")
		switch {
		case r.Method == http.MethodPost && q.Has("uploads"):
			initiated++
			payload = nil
			fmt.Fprint(w, `<InitiateMultipartUploadResult><UploadId>new</UploadId></InitiateMultipartUploadResult>`)
		case r.Method == http.MethodPut && q.Get("partNumber") != "":
			if q.Get("uploadId") != "new" || q.Get("partNumber") != "1" {
				t.Error("part did not use this invocation's exact upload/part")
			}
			raw, e := io.ReadAll(r.Body)
			if e != nil {
				t.Error(e)
			}
			if int64(len(raw)) != r.ContentLength {
				t.Error("part Content-Length differs from actual bytes")
			}
			payload = append(payload, raw...)
			w.Header().Set("ETag", `"owned-part"`)
		case r.Method == http.MethodPost && q.Get("uploadId") != "":
			if q.Get("uploadId") != "new" || r.Header.Get("If-None-Match") != "" {
				t.Error("overwrite completion changed ownership/condition")
			}
			raw, e := io.ReadAll(r.Body)
			if e != nil || !strings.Contains(string(raw), "owned-part") {
				t.Error("completion omitted uploaded part", e)
			}
			completed++
			if e = os.WriteFile(filepath.Join(dir, "uploaded"), payload, 0600); e != nil {
				t.Error(e)
			}
			if e = os.WriteFile(filepath.Join(dir, "committed"), []byte("committed"), 0600); e != nil {
				t.Error(e)
			}
			fmt.Fprint(w, `<CompleteMultipartUploadResult><ETag>"owned-object"</ETag></CompleteMultipartUploadResult>`)
		case r.Method == http.MethodDelete:
			aborted++
			if q.Get("uploadId") != "new" {
				t.Error("aborted someone else's exact-key multipart")
			}
			if e := os.WriteFile(filepath.Join(dir, "abort-argv"), []byte("--upload-id\n"+q.Get("uploadId")+"\n"), 0600); e != nil {
				t.Error(e)
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected multipart request %s", r.Method)
			w.WriteHeader(400)
		}
	}))
	t.Cleanup(func() {
		peer.Close()
		mu.Lock()
		defer mu.Unlock()
		if initiated == 0 || completed+aborted != initiated {
			t.Errorf("owned multipart disposition incomplete: initiated=%d completed=%d aborted=%d", initiated, completed, aborted)
		}
	})
	var params map[string]any
	if e := json.Unmarshal(row.Params, &params); e != nil {
		t.Fatal(e)
	}
	params["endpoint_url"] = peer.URL
	var e error
	row.Params, e = json.Marshal(params)
	if e != nil {
		t.Fatal(e)
	}
	return row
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
  bucket= key= upload= number= body= manifest= length= condition= json_source= json_mode=
  shift 2
  while [ "$#" -gt 0 ];do
   case "$1" in
    --bucket=*) bucket=${1#--bucket=};;
    --key=*) key=${1#--key=};;
    --upload-id=*) upload=${1#--upload-id=};;
    --part-number) shift;number=$1;;
    --body) shift;body=$1;;
    --cli-input-json) shift;json_source=${1#file://};;
    --cli-binary-format) shift;json_mode=$1;;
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
  if [ -n "$json_source" ]; then
   [ -z "$body$manifest$condition" ] || exit 28
   # The already-qualified native JSON/FIFO protocol; exec retains one owned
   # process leader. This fake proxy never writes a daemon payload file.
   exec /usr/bin/python3 -I -S -c 'import os, sys, json, base64, stat, signal, urllib.request
signal.alarm(8)
operation,target,upload,number,length,path,mode=sys.argv[1:]
if mode != "base64": raise SystemExit(28)
document=None
for _ in range(2):
    with open(path,"r",encoding="utf-8") as source:
        if not stat.S_ISFIFO(os.fstat(source.fileno()).st_mode): raise SystemExit(28)
        current=json.load(source)
    if document is not None and current != document: raise SystemExit(28)
    document=current
headers={"X-Fixture-Profile":os.environ.get("AWS_PROFILE",os.environ.get("AWS_DEFAULT_PROFILE","")),"X-Fixture-Config":os.environ.get("AWS_CONFIG_FILE",""),"X-Fixture-CA-Bundle":os.environ.get("AWS_CA_BUNDLE",""),"X-Fixture-Proxy":os.environ.get("HTTPS_PROXY",""),"X-Fixture-Access-Key-ID":os.environ.get("AWS_ACCESS_KEY_ID",""),"X-Fixture-Session-Token":os.environ.get("AWS_SESSION_TOKEN","")}
if operation == "s3api complete-multipart-upload":
    if set(document) != {"MultipartUpload"}: raise SystemExit(28)
    payload=json.dumps(document["MultipartUpload"],separators=(",",":"),sort_keys=True).encode("utf-8")
    method="POST";target += "?uploadId="+upload;reply={"ETag":"owned-object"}
else:
    if set(document) != {"Body"}: raise SystemExit(28)
    payload=base64.b64decode(document["Body"],validate=True)
    if len(payload) != int(length) or len(payload)>5*1024*1024: raise SystemExit(28)
    if operation == "s3api upload-part": target += "?partNumber="+number+"&uploadId="+upload;reply={"ETag":"owned-part"}
    elif operation == "s3api put-object": reply={"ETag":"owned-object"}
    else: raise SystemExit(28)
    method="PUT";headers["Content-Length"]=str(len(payload))
opener=urllib.request.build_opener(urllib.request.ProxyHandler({}))
try:
    with opener.open(urllib.request.Request(target,data=payload,headers=headers,method=method),timeout=4) as response:
        response.read(1024)
except Exception as error:
    sys.stderr.write("owned JSON proxy failed: "+type(error).__name__+" status="+str(getattr(error,"code","unknown"))+"\n");raise SystemExit(22)
print(json.dumps(reply))
' "$operation" "$target" "$upload" "$number" "$length" "$json_source" "$json_mode"
  fi
  case "$operation" in
   's3api create-multipart-upload')
    /usr/bin/curl --silent --show-error --fail --max-time 4 --noproxy '*' -H "X-Fixture-Profile: ${AWS_PROFILE:-$AWS_DEFAULT_PROFILE}" -H "X-Fixture-Config: $AWS_CONFIG_FILE" -H "X-Fixture-CA-Bundle: $AWS_CA_BUNDLE" -H "X-Fixture-Proxy: $HTTPS_PROXY" -H "X-Fixture-Access-Key-ID: $AWS_ACCESS_KEY_ID" -H "X-Fixture-Session-Token: $AWS_SESSION_TOKEN" -X POST "$target?uploads" >/dev/null || exit $?
    printf '{"UploadId":"new"}';;
   's3api upload-part')
    [ -f "$body" ] || exit 28
    /usr/bin/curl --silent --show-error --fail --max-time 4 --noproxy '*' -H "X-Fixture-Profile: ${AWS_PROFILE:-$AWS_DEFAULT_PROFILE}" -H "X-Fixture-Config: $AWS_CONFIG_FILE" -H "X-Fixture-CA-Bundle: $AWS_CA_BUNDLE" -H "X-Fixture-Proxy: $HTTPS_PROXY" -H "X-Fixture-Access-Key-ID: $AWS_ACCESS_KEY_ID" -H "X-Fixture-Session-Token: $AWS_SESSION_TOKEN" -H "Content-Length: $length" --upload-file "$body" "$target?partNumber=$number&uploadId=$upload" >/dev/null || exit $?
    printf '{"ETag":"owned-part"}';;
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
