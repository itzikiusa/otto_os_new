package clickhousetransfer

import (
	"context"
	"errors"
	"io"
	"otto/internal/dbdrivers/rawtransfer"
)

// ImportReader owns the browser/file input and applies the configured artifact
// byte budget. The DB wrapper checks actual scope before reading any bytes.
func (s *Service) ImportReader(ctx context.Context, connection, user string, req rawtransfer.RawImportRequest, body io.ReadCloser, confirm bool) (rawtransfer.RawResult, error) {
	if body == nil {
		return rawtransfer.RawResult{}, errors.New("transfer input is required")
	}
	defer body.Close()
	run, done, e := s.begin(ctx)
	if e != nil {
		return rawtransfer.RawResult{}, e
	}
	defer done()
	return s.db.RawImport(run, connection, user, req, &boundedArtifactSource{ReadCloser: body, maximum: uint64(s.spools.maximum)}, confirm)
}

// ExportWriter emits nothing until the actual query has verified completion and
// the complete artifact is bounded on disk. The destination remains caller-owned.
func (s *Service) ExportWriter(ctx context.Context, connection, user string, req rawtransfer.RawExportRequest, dst io.Writer) (rawtransfer.RawResult, error) {
	return s.exportWriter(ctx, connection, user, req, dst, nil)
}

// ArtifactInfo describes only a bounded spool whose actual ClickHouse terminal
// completion has been verified. It contains no connection or credential data.
type ArtifactInfo struct {
	Bytes      uint64
	Completion string
}

// ExportWriterPrepared calls prepare within the admitted publication lifetime,
// after the fresh resource guard and before reading any artifact bytes. A
// preparation failure publishes nothing. For empty artifacts it does not force
// an HTTP write, allowing the caller's final credential guard to finish first.
func (s *Service) ExportWriterPrepared(ctx context.Context, connection, user string, req rawtransfer.RawExportRequest, dst io.Writer, prepare func(ArtifactInfo) error) (rawtransfer.RawResult, error) {
	if prepare == nil {
		return rawtransfer.RawResult{}, errors.New("transfer metadata preparation is required")
	}
	return s.exportWriter(ctx, connection, user, req, dst, prepare)
}
func (s *Service) exportWriter(ctx context.Context, connection, user string, req rawtransfer.RawExportRequest, dst io.Writer, prepare func(ArtifactInfo) error) (rawtransfer.RawResult, error) {
	if dst == nil {
		return rawtransfer.RawResult{}, errors.New("transfer writer is required")
	}
	run, done, e := s.begin(ctx)
	if e != nil {
		return rawtransfer.RawResult{}, e
	}
	defer done()
	spool, result, e := s.exportSpool(run, connection, user, req)
	if e != nil {
		return result, e
	}
	defer spool.Close()
	_, e = s.publishSpool(run, connection, user, req, spool, nil, func(ctx context.Context, body io.ReadCloser, length uint64) (URLUploadResult, error) {
		if prepare != nil {
			if e := prepare(ArtifactInfo{Bytes: length, Completion: result.Completion}); e != nil {
				return URLUploadResult{}, e
			}
		}
		if length == 0 {
			if prepare != nil {
				return URLUploadResult{}, nil
			}
			_, e := dst.Write(nil)
			return URLUploadResult{}, e
		}
		n, e := io.CopyBuffer(dst, &contextReader{ctx: ctx, source: body}, make([]byte, 64*1024))
		return URLUploadResult{Bytes: uint64(n)}, e
	})
	return result, e
}

type contextReader struct {
	ctx    context.Context
	source io.Reader
}

func (r *contextReader) Read(p []byte) (int, error) {
	if e := r.ctx.Err(); e != nil {
		return 0, e
	}
	return r.source.Read(p)
}

// RunAuthorized keeps the original HTTP credential and central host policy live
// for synchronous streaming operations, using the same joined guard as jobs.
func (s *Service) RunAuthorized(ctx context.Context, authorize LiveAuthorization, execute func(context.Context) error) error {
	if authorize == nil || execute == nil {
		return errors.New("live authorization and operation are required")
	}
	if e := authorize(ctx); e != nil {
		return e
	}
	run, done, e := s.begin(ctx)
	if e != nil {
		return e
	}
	defer done()
	run, cancel := context.WithCancel(run)
	defer cancel()
	lease, e := watchCredential(run, authorize, cancel)
	if e != nil {
		return e
	}
	operationErr := execute(run)
	if refused := lease.stop(); refused != nil {
		return refused
	}
	if operationErr != nil {
		return operationErr
	}
	return authorize(run)
}
