package managedartifact

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

type fixtureRoundTrip func(*http.Request) (*http.Response, error)

func (f fixtureRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func artifactFixture(t *testing.T) (string, Artifact, string) {
	t.Helper()
	root := t.TempDir()
	if e := os.Chmod(root, 0700); e != nil {
		t.Fatal(e)
	}
	data := "synthetic never-executed binary bytes"
	sum := sha256.Sum256([]byte(data))
	artifact := Artifact{LatestStableVersion, "darwin", "arm64", "clickhouse-macos-aarch64", "https://github.com/ClickHouse/ClickHouse/releases/download/v26.10.2.103-stable/clickhouse-macos-aarch64", hex.EncodeToString(sum[:]), int64(len(data))}
	return root, artifact, data
}
func TestManagedArtifactOfficialVersionAndMetadataPins(t *testing.T) {
	arm, e := LatestStable("darwin", "arm64")
	if e != nil || arm.Version != "26.10.2.103" || arm.SHA256 != "7f43a3c4d5f41e42ae6ec275c1531ca44b6018caae15217394fd85181ca1df59" || arm.Bytes != 190539601 {
		t.Fatal(arm, e)
	}
	intel, e := LatestStable("darwin", "amd64")
	if e != nil || intel.SHA256 != "8bdb041c299a849ebd9bbba72ffca925a24482abec690ae698be63818eece1ab" || intel.Bytes != 200810233 {
		t.Fatal(intel, e)
	}
	if _, e := LatestStable("windows", "arm64"); e == nil {
		t.Fatal("unpinned platform accepted")
	}
}
func TestManagedArtifactVerifiedVersionedPublicationPreservesExistingBinary(t *testing.T) {
	root, artifact, data := artifactFixture(t)
	legacy := filepath.Join(root, "old-clickhouse")
	if e := os.WriteFile(legacy, []byte("old binary must remain"), 0700); e != nil {
		t.Fatal(e)
	}
	calls := 0
	client := &http.Client{Transport: fixtureRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "GET" || r.URL.String() != artifact.URL {
			t.Fatal(r.Method, r.URL)
		}
		return &http.Response{StatusCode: 200, ContentLength: artifact.Bytes, Body: io.NopCloser(strings.NewReader(data)), Header: make(http.Header), Request: r}, nil
	})}
	candidate, e := acquireArtifact(context.Background(), root, artifact, client)
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(candidate.Path, LatestStableVersion) || !strings.HasPrefix(candidate.Path, root+string(os.PathSeparator)) {
		t.Fatal(candidate)
	}
	if raw, e := os.ReadFile(legacy); e != nil || string(raw) != "old binary must remain" {
		t.Fatal("legacy binary changed", e)
	}
	again, e := acquireArtifact(context.Background(), root, artifact, client)
	if e != nil || again.Path != candidate.Path || calls != 1 {
		t.Fatal(again, e, calls)
	}
	if e := os.Chmod(candidate.Path, 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(candidate.Path, []byte("bad existing artifact"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := acquireArtifact(context.Background(), root, artifact, client); e == nil || calls != 1 {
		t.Fatal("existing changed file overwritten or redownloaded", e, calls)
	}
}
func TestManagedArtifactBadDigestLengthAndRedirectNeverPublishes(t *testing.T) {
	for _, body := range []string{"bad", strings.Repeat("x", len("synthetic never-executed binary bytes")), "synthetic never-executed binary bytes trailing"} {
		t.Run(body, func(t *testing.T) {
			root, artifact, _ := artifactFixture(t)
			client := &http.Client{Transport: fixtureRoundTrip(func(r *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, ContentLength: -1, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header), Request: r}, nil
			})}
			candidate, e := acquireArtifact(context.Background(), root, artifact, client)
			if e == nil {
				t.Fatal("invalid artifact accepted")
			}
			if _, e := os.Lstat(candidate.Path); !os.IsNotExist(e) {
				t.Fatal("failed artifact published")
			}
		})
	}
	for _, address := range []string{"http://github.com/file", "https://untrusted.example/file"} {
		u, _ := url.Parse(address)
		if e := allowedRedirect(&http.Request{URL: u}, nil); e == nil {
			t.Fatal("unapproved redirect accepted")
		}
	}
}
func TestManagedArtifactRefusesSymlinkNamespaceWithoutTouchingTarget(t *testing.T) {
	root, artifact, _ := artifactFixture(t)
	outside := t.TempDir()
	if e := os.Symlink(outside, filepath.Join(root, "clickhouse")); e != nil {
		t.Fatal(e)
	}
	if _, e := acquireArtifact(context.Background(), root, artifact, nil); e == nil {
		t.Fatal("symlink artifact namespace accepted")
	}
	entries, e := os.ReadDir(outside)
	if e != nil || len(entries) != 0 {
		t.Fatal("symlink target touched", e)
	}
}

type blockingDownload struct {
	entered, closed     chan struct{}
	readOnce, closeOnce sync.Once
	closes              atomic.Int32
}

func (b *blockingDownload) Read([]byte) (int, error) {
	b.readOnce.Do(func() { close(b.entered) })
	<-b.closed
	return 0, io.ErrClosedPipe
}
func (b *blockingDownload) Close() error {
	b.closeOnce.Do(func() { b.closes.Add(1); close(b.closed) })
	return nil
}
func TestManagedArtifactCancellationClosesAndJoinsOriginalBodyWithoutPublication(t *testing.T) {
	root, artifact, _ := artifactFixture(t)
	body := &blockingDownload{entered: make(chan struct{}), closed: make(chan struct{})}
	client := &http.Client{Transport: fixtureRoundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, ContentLength: artifact.Bytes, Body: body, Header: make(http.Header), Request: r}, nil
	})}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		candidate, e := acquireArtifact(ctx, root, artifact, client)
		if _, se := os.Lstat(candidate.Path); !os.IsNotExist(se) {
			t.Error("canceled preparation published artifact", se)
		}
		done <- e
	}()
	<-body.entered
	cancel()
	if e := <-done; !errors.Is(e, context.Canceled) || body.closes.Load() != 1 {
		t.Fatal("original body cancellation not joined", e, body.closes.Load())
	}
}

func TestManagedArtifactRetainsStricterProvidedRedirectPolicy(t *testing.T) {
	root, artifact, _ := artifactFixture(t)
	denied := errors.New("source transport denies redirect")
	calls := 0
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return denied }, Transport: fixtureRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 302, Header: http.Header{"Location": []string{"https://release-assets.githubusercontent.com/synthetic"}}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
	})}
	if _, e := acquireArtifact(context.Background(), root, artifact, client); !errors.Is(e, denied) || calls != 1 {
		t.Fatal("provided transport policy weakened", e, calls)
	}
}
