package aws

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type cliFixtureBlockedBody struct {
	started, closed, exited chan struct{}
	readOnce, closeOnce     sync.Once
	closeCalls              atomic.Int32
}

func (b *cliFixtureBlockedBody) Read([]byte) (int, error) {
	b.readOnce.Do(func() { close(b.started) })
	<-b.closed
	select {
	case <-b.exited:
	default:
		close(b.exited)
	}
	return 0, context.Canceled
}
func (b *cliFixtureBlockedBody) Close() error {
	b.closeCalls.Add(1)
	b.closeOnce.Do(func() { close(b.closed) })
	return nil
}

func TestS3CLIUploadCancellationJoinsOriginalSourceBeforeExactAbort(t *testing.T) {
	for _, abortStatus := range []int{http.StatusNoContent, http.StatusServiceUnavailable} {
		t.Run(fmt.Sprint(abortStatus), func(t *testing.T) {
			s, user, _, _ := serviceFixture(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			body := &cliFixtureBlockedBody{started: make(chan struct{}), closed: make(chan struct{}), exited: make(chan struct{})}
			var aborts atomic.Int32
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				switch {
				case r.Method == "POST" && q.Has("uploads"):
					fmt.Fprint(w, `<InitiateMultipartUploadResult><UploadId>new</UploadId></InitiateMultipartUploadResult>`)
				case r.Method == "DELETE":
					aborts.Add(1)
					if q.Get("uploadId") != "new" {
						t.Error("abort did not use exact captured UploadId")
					}
					select {
					case <-body.exited:
					default:
						t.Error("abort started before original blocked Read joined")
					}
					if body.closeCalls.Load() != 1 {
						t.Error("original source Close not exactly once before abort")
					}
					w.WriteHeader(abortStatus)
				default:
					t.Error("cancelled incomplete body reached part/completion")
					w.WriteHeader(400)
				}
			}))
			defer peer.Close()
			account, e := s.Create(context.Background(), user.ID, UpsertAccountRequest{Name: ptr("blocked source"), AuthMode: ptr(AccessKeys), AccessKeyID: ptr("A"), SecretAccessKey: ptr("fixture-private"), EndpointURL: ptr(peer.URL)})
			if e != nil {
				t.Fatal(e)
			}
			row, e := s.Repo.Get(context.Background(), account.ID)
			if e != nil {
				t.Fatal(e)
			}
			binary, e := s.binary()
			if e != nil {
				t.Fatal(e)
			}
			if e = os.WriteFile(binary, []byte(sourceS3CLIProxyScript), 0700); e != nil {
				t.Fatal(e)
			}
			result := make(chan error, 1)
			go func() {
				_, err := s.UploadS3Stream(ctx, row, "private-bucket", "blocked.bin", body, 10, nil, nil)
				result <- err
			}()
			// A failed test still unblocks and joins this exact original operation.
			returned := false
			defer func() {
				cancel()
				if !returned {
					body.closeOnce.Do(func() { close(body.closed) })
					select {
					case <-result:
					case <-time.After(15 * time.Second):
						t.Error("original upload remains unjoined")
					}
				}
			}()
			select {
			case <-body.started:
			case <-time.After(5 * time.Second):
				t.Fatal("actual original source Read not reached")
			}
			cancel()
			var err error
			select {
			case err = <-result:
				returned = true
			case <-time.After(15 * time.Second):
				t.Fatal("cancelled original upload did not return after cleanup")
			}
			if err == nil || !errors.Is(err, context.Canceled) {
				t.Fatal("primary cancellation lost", err)
			}
			if aborts.Load() != 1 || body.closeCalls.Load() != 1 {
				t.Fatal("original source/exact abort was not joined once", aborts.Load(), body.closeCalls.Load())
			}
			select {
			case <-body.exited:
			default:
				t.Fatal("upload returned before original source Read exited")
			}
			if abortStatus == 503 && (!strings.Contains(err.Error(), "remote cleanup is unconfirmed") || !strings.Contains(err.Error(), "503")) {
				t.Fatal("abort failure lost primary diagnostic", err)
			}
			dirs, e := filepath.Glob(filepath.Join(s.dataDir, "s3-owned-upload-*"))
			if e != nil || len(dirs) != 0 {
				t.Fatal("owned part/manifest directory survived joined return", dirs, e)
			}
		})
	}
}

func TestS3CLIExplicitPathStylePreservesOriginalConfigAndInheritedEnvironment(t *testing.T) {
	s, user, _, _ := serviceFixture(t)
	home := t.TempDir()
	original := filepath.Join(home, "config")
	ca := filepath.Join(home, "fixture-ca")
	const config = "[profile fixture]\nregion = us-east-1\ns3 =\n    addressing_style = virtual\n"
	if e := os.WriteFile(original, []byte(config), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(ca, []byte("synthetic CA path fixture only"), 0600); e != nil {
		t.Fatal(e)
	}
	s.runner = NewRunner([]string{"PATH=/usr/bin:/bin", "HOME=" + home, "AWS_DEFAULT_PROFILE=fixture", "AWS_CONFIG_FILE=" + original, "AWS_CA_BUNDLE=" + ca, "HTTPS_PROXY=http://127.0.0.1:9", "AWS_MAX_ATTEMPTS=3"})
	var mu sync.Mutex
	var copied []string
	var parts, completes atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Fixture-Profile") != "fixture" || r.Header.Get("X-Fixture-CA-Bundle") != ca || r.Header.Get("X-Fixture-Proxy") != "http://127.0.0.1:9" {
			t.Error("inherited CLI profile/CA/proxy environment changed")
		}
		path := r.Header.Get("X-Fixture-Config")
		raw, e := os.ReadFile(path)
		if e != nil || path == original || !strings.HasPrefix(string(raw), config) || !strings.Contains(string(raw), "private fixture addressing=path") {
			t.Error("explicit addressing did not use private original-byte config copy", e)
		}
		mu.Lock()
		copied = append(copied, path)
		mu.Unlock()
		q := r.URL.Query()
		switch {
		case r.Method == "POST" && q.Has("uploads"):
			fmt.Fprint(w, `<InitiateMultipartUploadResult><UploadId>new</UploadId></InitiateMultipartUploadResult>`)
		case r.Method == "PUT":
			parts.Add(1)
			raw, e := io.ReadAll(r.Body)
			if e != nil || string(raw) != "data" || r.ContentLength != 4 || q.Get("uploadId") != "new" {
				t.Error("part bytes/length/owner changed", e)
			}
			w.Header().Set("ETag", `"owned-part"`)
		case r.Method == "POST" && q.Get("uploadId") == "new":
			completes.Add(1)
			raw, e := io.ReadAll(r.Body)
			if e != nil || !strings.Contains(string(raw), "owned-part") {
				t.Error("completion did not retain owned part", e)
			}
			fmt.Fprint(w, `<CompleteMultipartUploadResult><ETag>"owned-object"</ETag></CompleteMultipartUploadResult>`)
		default:
			t.Error("unexpected request for successful config test")
			w.WriteHeader(400)
		}
	}))
	defer peer.Close()
	account, e := s.Create(context.Background(), user.ID, UpsertAccountRequest{Name: ptr("config fixture"), AuthMode: ptr(AccessKeys), AccessKeyID: ptr("A"), SecretAccessKey: ptr("fixture-private"), EndpointURL: ptr(peer.URL)})
	if e != nil {
		t.Fatal(e)
	}
	row, e := s.Repo.Get(context.Background(), account.ID)
	if e != nil {
		t.Fatal(e)
	}
	binary, e := s.binary()
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(binary, []byte(sourceS3CLIProxyScript), 0700); e != nil {
		t.Fatal(e)
	}
	n, e := s.UploadS3CLIArtifact(context.Background(), row, "private-bucket", "config.bin", io.NopCloser(strings.NewReader("data")), 4, nil, nil, true, false)
	if e != nil || n != 4 || parts.Load() != 1 || completes.Load() != 1 {
		t.Fatal("explicit CLI config upload failed", n, e, parts.Load(), completes.Load())
	}
	raw, e := os.ReadFile(original)
	if e != nil || string(raw) != config {
		t.Fatal("original AWS config bytes mutated", e)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(copied) != 3 {
		t.Fatal("expected init/part/complete config receipts", len(copied))
	}
	for _, path := range copied {
		if _, e := os.Stat(path); !os.IsNotExist(e) {
			t.Fatal("owned config copy survived all original CLI joins", e)
		}
	}
	dirs, e := filepath.Glob(filepath.Join(s.dataDir, "s3-owned-upload-*"))
	if e != nil || len(dirs) != 0 {
		t.Fatal("owned upload directory survived", dirs, e)
	}
}

func TestS3CLIZeroLengthTrailingByteDoesNotPublish(t *testing.T) {
	s, user, _, _ := serviceFixture(t)
	var requests atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		t.Error("nonempty zero-length source reached publication")
		w.WriteHeader(500)
	}))
	defer peer.Close()
	a, e := s.Create(context.Background(), user.ID, UpsertAccountRequest{Name: ptr("zero EOF fixture"), AuthMode: ptr(AccessKeys), AccessKeyID: ptr("A"), SecretAccessKey: ptr("fixture-private"), EndpointURL: ptr(peer.URL)})
	if e != nil {
		t.Fatal(e)
	}
	row, e := s.Repo.Get(context.Background(), a.ID)
	if e != nil {
		t.Fatal(e)
	}
	binary, e := s.binary()
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(binary, []byte(sourceS3CLIProxyScript), 0700); e != nil {
		t.Fatal(e)
	}
	n, e := s.UploadS3Stream(context.Background(), row, "private-bucket", "zero.bin", io.NopCloser(strings.NewReader("x")), 0, nil, nil)
	if e == nil || n != 0 || !strings.Contains(e.Error(), "longer than its Content-Length") || requests.Load() != 0 {
		t.Fatal("zero-length source EOF not checked before publication", n, e, requests.Load())
	}
	paths, e := os.ReadFile(filepath.Join(filepath.Dir(binary), "s3api-paths"))
	if e == nil || !os.IsNotExist(e) {
		t.Fatal("zero-length nonempty body invoked S3 publication", string(paths), e)
	}
	dirs, e := filepath.Glob(filepath.Join(s.dataDir, "s3-owned-upload-*"))
	if e != nil || len(dirs) != 0 {
		t.Fatal("zero-length failure retained owned part directory", dirs, e)
	}
}
