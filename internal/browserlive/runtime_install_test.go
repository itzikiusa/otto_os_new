package browserlive

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"otto/internal/transcript"
	"sync"
	"testing"
	"time"
)

type runtimeArchiveFetcher struct {
	body    []byte
	entered chan struct{}
	release <-chan struct{}
	once    sync.Once
}

func (f *runtimeArchiveFetcher) Open(ctx context.Context, _ string) (*uint64, DownloadStream, error) {
	if f.entered != nil {
		f.once.Do(func() { close(f.entered) })
	}
	if f.release != nil {
		select {
		case <-f.release:
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
	}
	size := uint64(len(f.body))
	return &size, &runtimeArchiveStream{body: f.body}, nil
}

type runtimeArchiveStream struct{ body []byte }

func (s *runtimeArchiveStream) Next(ctx context.Context) ([]byte, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if s.body == nil {
		return nil, nil
	}
	body := s.body
	s.body = nil
	return body, nil
}
func (*runtimeArchiveStream) Close() error { return nil }

type runtimeArchiveExtractor struct{ exe string }

func (e runtimeArchiveExtractor) Extract(ctx context.Context, archive, destination string) error {
	path := transcript.JoinPath(destination, e.exe)
	parent := transcript.ParentPath(path)
	if parent != nil {
		if err := os.MkdirAll(*parent, 0777); err != nil {
			return err
		}
	}
	return os.WriteFile(path, []byte("fixture binary"), 0666)
}

type runtimeInstallHooks struct {
	NoopHooks
	terminal chan InstallJob
	mutate   bool
}

func (h *runtimeInstallHooks) InstallProgress(job InstallJob) {
	if job.State.Terminal() {
		h.terminal <- *cloneRuntimeInstall(&job)
	}
	if h.mutate && job.TotalBytes != nil {
		*job.TotalBytes = 0
	}
}
func runtimeArchiveCatalog(body []byte) []Pin {
	catalog := fixtureRuntimeCatalog()
	sum := sha256.Sum256(body)
	for i := range catalog {
		catalog[i].Size = uint64(len(body))
		catalog[i].SHA256 = hex.EncodeToString(sum[:])
	}
	return catalog
}
func TestRuntimeInstallSingleFlightProgressAndIdempotency(t *testing.T) {
	body := []byte("verified fake archive")
	release := make(chan struct{})
	fetcher := &runtimeArchiveFetcher{body: body, entered: make(chan struct{}), release: release}
	hooks := &runtimeInstallHooks{terminal: make(chan InstallJob, 1), mutate: true}
	runtime := runtimeFixture(t, func(options *RuntimeOptions) {
		options.Catalog = runtimeArchiveCatalog(body)
		options.Fetcher = fetcher
		options.Extractor = runtimeArchiveExtractor{exe: "bin/chrome"}
		options.Hooks = hooks
	})
	job, e := runtime.StartInstall(Chrome)
	if e != nil || job.State != InstallDownloading {
		t.Fatal(job, e)
	}
	<-fetcher.entered
	_, e = runtime.StartInstall(ChromeHeadlessShell)
	var live *LiveError
	if !errors.As(e, &live) || live.Kind != LiveConflict {
		t.Fatal(e)
	}
	snapshot := runtime.Status()
	if snapshot.Install == nil || snapshot.Install.TotalBytes == nil {
		t.Fatal(snapshot)
	}
	*snapshot.Install.TotalBytes = 1
	if got := runtime.Status().Install; got.TotalBytes == nil || *got.TotalBytes != uint64(len(body)) {
		t.Fatal("status copy aliases runtime state", got)
	}
	close(release)
	select {
	case final := <-hooks.terminal:
		if final.State != InstallInstalled || final.ReceivedBytes != uint64(len(body)) || final.TotalBytes == nil || *final.TotalBytes != uint64(len(body)) {
			t.Fatal(final)
		}
	case <-time.After(time.Second):
		t.Fatal("install did not finish")
	}
	status := runtime.Status()
	if !status.Builds[0].Installed || status.Install.State != InstallInstalled || status.Install.TotalBytes == nil || *status.Install.TotalBytes != uint64(len(body)) {
		t.Fatal(status)
	}
	again, e := runtime.StartInstall(Chrome)
	if e != nil || again.State != InstallInstalled || again.ReceivedBytes != uint64(len(body)) || again.FinishedAt == nil || *again.FinishedAt != again.StartedAt {
		t.Fatal(again, e)
	}
}
func TestRuntimeShutdownCancelsAndJoinsInstall(t *testing.T) {
	body := []byte("archive")
	fetcher := &runtimeArchiveFetcher{body: body, entered: make(chan struct{}), release: make(chan struct{})}
	hooks := &runtimeInstallHooks{terminal: make(chan InstallJob, 1)}
	runtime := runtimeFixture(t, func(options *RuntimeOptions) {
		options.Catalog = runtimeArchiveCatalog(body)
		options.Fetcher = fetcher
		options.Extractor = runtimeArchiveExtractor{exe: "bin/chrome"}
		options.Hooks = hooks
	})
	if _, e := runtime.StartInstall(Chrome); e != nil {
		t.Fatal(e)
	}
	<-fetcher.entered
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if e := runtime.Shutdown(ctx); e != nil {
		t.Fatal(e)
	}
	select {
	case final := <-hooks.terminal:
		if final.State != InstallFailed || final.Error == nil {
			t.Fatal(final)
		}
	default:
		t.Fatal("install task was not joined")
	}
	runtime.installMu.Lock()
	active := runtime.installing
	runtime.installMu.Unlock()
	if active {
		t.Fatal("install admission still active after shutdown")
	}
}
