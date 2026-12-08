package clickhousetransfer

import (
	"context"
	"errors"
	"io"
	"sync"

	"otto/internal/aws"
	"otto/internal/dbdrivers/rawtransfer"
	"otto/internal/dbviewer"
	"otto/internal/state"
)

// Options requires the actual scoped DB service, not a credential/config getter
// or a successful transfer callback. AWS may be absent for supplied-URL/local
// operations; account-backed operations require the real AWS service.
type Options struct {
	Database *dbviewer.Service
	AWS      *aws.Service
	Store    *state.Store
	URLs     *URLTransport
	// AccountURLs is an explicitly host-composed account-origin transport. Only
	// internally generated, currently authorized account presigns can use it.
	// Nil preserves the URLs transport; it never enables an unguarded default.
	AccountURLs         *URLTransport
	Spools              *Spooler
	Context             context.Context
	JobLimit, MaxActive int
}
type Service struct {
	db          *dbviewer.Service
	aws         *aws.Service
	store       *state.Store
	urls        *URLTransport
	accountURLs *URLTransport
	spools      *Spooler
	ctx         context.Context
	cancel      context.CancelFunc
	mu          sync.Mutex
	closed      bool
	live        sync.WaitGroup
	jobs        map[string]*jobEntry
	maximumJobs int
	jobSlots    chan struct{}
}

func New(o Options) (*Service, error) {
	if o.Database == nil || o.Store == nil || o.URLs == nil || o.Spools == nil {
		return nil, errors.New("transfer service requires scoped database, state, URL transport and owned spool services")
	}
	if o.Context == nil {
		o.Context = context.Background()
	}
	if o.JobLimit <= 0 {
		o.JobLimit = 128
	}
	if o.MaxActive <= 0 {
		o.MaxActive = 2
	}
	if o.AccountURLs == nil {
		o.AccountURLs = o.URLs
	}
	ctx, cancel := context.WithCancel(o.Context)
	return &Service{db: o.Database, aws: o.AWS, store: o.Store, urls: o.URLs, accountURLs: o.AccountURLs, spools: o.Spools, ctx: ctx, cancel: cancel, jobs: map[string]*jobEntry{}, maximumJobs: o.JobLimit, jobSlots: make(chan struct{}, o.MaxActive)}, nil
}
func (s *Service) begin(ctx context.Context) (context.Context, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, nil, errors.New("transfer service is closed")
	}
	owned, release, e := s.db.AdmitOperation(ctx)
	if e != nil {
		return nil, nil, e
	}
	s.live.Add(1)
	run, cancel := context.WithCancel(owned)
	stop := context.AfterFunc(s.ctx, cancel)
	return run, func() { stop(); cancel(); release(); s.live.Done() }, nil
}
func (s *Service) Close() error {
	s.mu.Lock()
	s.closed = true
	s.cancel()
	s.mu.Unlock()
	s.live.Wait()
	primary := s.urls.Close()
	if s.accountURLs != s.urls {
		return errors.Join(primary, s.accountURLs.Close())
	}
	return primary
}
func (s *Service) Capabilities(ctx context.Context, connection, user string, database *string) (rawtransfer.RawCapabilities, error) {
	run, done, e := s.begin(ctx)
	if e != nil {
		return rawtransfer.RawCapabilities{}, e
	}
	defer done()
	return s.db.RawCapabilities(run, connection, user, database)
}
func (s *Service) Formats(ctx context.Context, connection, user string, database *string) ([]rawtransfer.FormatInfo, error) {
	run, done, e := s.begin(ctx)
	if e != nil {
		return nil, e
	}
	defer done()
	return s.db.DiscoverFormats(run, connection, user, database)
}
func cloneURL(v aws.S3SignedURL) aws.S3SignedURL {
	copy := v
	copy.Headers = make(map[string]string, len(v.Headers))
	for k, h := range v.Headers {
		copy.Headers[k] = h
	}
	return copy
}

// lazyURLBody opens the remote source only after the actual DB wrapper has
// checked authorization and starts consuming its owned input. Denial is not a
// remote GET, and Close before the first read never touches the URL.
type lazyURLBody struct {
	ctx    context.Context
	cancel context.CancelFunc
	open   func(context.Context) (io.ReadCloser, error)
	mu     sync.Mutex
	body   io.ReadCloser
	closed bool
}

func (b *lazyURLBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return 0, io.ErrClosedPipe
	}
	if b.body == nil {
		body, e := b.open(b.ctx)
		if e != nil {
			return 0, e
		}
		b.body = body
	}
	return b.body.Read(p)
}
func (b *lazyURLBody) Close() error {
	b.cancel()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil
	}
	b.closed = true
	if b.body != nil {
		return b.body.Close()
	}
	return nil
}
func (s *Service) ImportURL(ctx context.Context, connection, user string, req rawtransfer.RawImportRequest, source aws.S3SignedURL, confirm bool) (rawtransfer.RawResult, error) {
	run, done, e := s.begin(ctx)
	if e != nil {
		return rawtransfer.RawResult{}, e
	}
	defer done()
	bodyCtx, cancel := context.WithCancel(run)
	spec := cloneURL(source)
	body := &lazyURLBody{ctx: bodyCtx, cancel: cancel, open: func(ctx context.Context) (io.ReadCloser, error) {
		download, e := s.urls.Download(ctx, spec)
		if e != nil {
			return nil, e
		}
		return &boundedArtifactSource{ReadCloser: download.Body, maximum: uint64(s.spools.maximum)}, nil
	}}
	defer body.Close()
	return s.db.RawImport(run, connection, user, req, body, confirm)
}

type capturedExport struct {
	result rawtransfer.RawResult
	err    error
}

func (s *Service) exportSpool(ctx context.Context, connection, user string, req rawtransfer.RawExportRequest) (*Spool, rawtransfer.RawResult, error) {
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	reader, writer := io.Pipe()
	defer reader.Close()
	finished := make(chan capturedExport, 1)
	go func() {
		result, e := s.db.RawExport(run, connection, user, req, writer)
		if e == nil && !verifiedExportCompletion(result.Completion) {
			e = errors.New("ClickHouse export lacks verified final completion")
		}
		_ = writer.CloseWithError(e)
		finished <- capturedExport{result, e}
	}()
	spool, copyErr := s.spools.Spool(run, reader)
	if copyErr != nil {
		cancel()
		_ = reader.Close()
	}
	result := <-finished
	if copyErr != nil {
		if result.err != nil && !errors.Is(result.err, context.Canceled) && !errors.Is(result.err, io.ErrClosedPipe) {
			return nil, result.result, result.err
		}
		return nil, result.result, copyErr
	}
	if result.err != nil {
		_ = spool.Close()
		return nil, result.result, result.err
	}
	return spool, result.result, nil
}

// ExportURL verifies and bounds a complete artifact before issuing a single
// presigned PUT. A query exception or missing terminator cannot publish a
// partially generated object. The spool is removed on every return.
func (s *Service) ExportURL(ctx context.Context, connection, user string, req rawtransfer.RawExportRequest, destination aws.S3SignedURL) (rawtransfer.RawResult, URLUploadResult, error) {
	run, done, e := s.begin(ctx)
	if e != nil {
		return rawtransfer.RawResult{}, URLUploadResult{}, e
	}
	defer done()
	spool, result, e := s.exportSpool(run, connection, user, req)
	if e != nil {
		return result, URLUploadResult{}, e
	}
	defer spool.Close()
	uploaded, e := s.publishSpool(run, connection, user, req, spool, nil, func(ctx context.Context, body io.ReadCloser, length uint64) (URLUploadResult, error) {
		return s.urls.Upload(ctx, cloneURL(destination), body, length)
	})
	return result, uploaded, e
}

func (s *Service) authorizeExport(ctx context.Context, connection, user string, req rawtransfer.RawExportRequest) error {
	if e := s.authorizeJob(ctx, user, connection, req.Database, "export"); e != nil {
		return e
	}
	// A database name may itself start with "db:"; pass an explicitly encoded
	// node rather than accidentally treating that name as the scope prefix.
	node := "db:" + req.Database
	return s.db.GuardExport(ctx, connection, user, req.Statement, &node)
}

// publishSpool keeps current DB and optional destination authority live until
// the destination acknowledges the complete artifact. The callback receives an
// owned, bounded file stream, never query cells or an in-memory artifact.
func (s *Service) publishSpool(ctx context.Context, connection, user string, req rawtransfer.RawExportRequest, spool *Spool, extra LiveAuthorization, publish func(context.Context, io.ReadCloser, uint64) (URLUploadResult, error)) (URLUploadResult, error) {
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	authorize := func(ctx context.Context) error {
		if e := s.authorizeExport(ctx, connection, user, req); e != nil {
			return e
		}
		if extra != nil {
			return extra(ctx)
		}
		return nil
	}
	if e := authorize(run); e != nil {
		return URLUploadResult{}, e
	}
	file, e := spool.Open()
	if e != nil {
		return URLUploadResult{}, e
	}
	defer file.Close()
	lease, e := watchCredential(run, authorize, cancel)
	if e != nil {
		return URLUploadResult{}, e
	}
	uploaded, uploadErr := publish(run, file, uint64(spool.Size))
	if refused := lease.stop(); refused != nil {
		return uploaded, refused
	}
	if uploadErr != nil {
		return uploaded, uploadErr
	}
	if e = authorize(run); e != nil {
		return uploaded, e
	}
	return uploaded, nil
}

func verifiedExportCompletion(completion string) bool {
	return completion == "framed-final-progress" || completion == "tagged-http-eof" || completion == "native-end-of-stream"
}
