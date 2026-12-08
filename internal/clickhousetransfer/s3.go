package clickhousetransfer

import (
	"context"
	"io"
	"otto/internal/dbdrivers/rawtransfer"
	"strconv"
	"strings"

	"otto/internal/access"
	"otto/internal/aws"
	"otto/internal/core"
	"otto/internal/identity"
)

// accountFor reloads current user and resource grants before credentials are
// resolved. A read URL and a write URL require different bucket authority.
func (s *Service) accountFor(ctx context.Context, userID, accountID, bucket, operation string) (aws.AccountRow, error) {
	if s.aws == nil {
		return aws.AccountRow{}, core.Error{Kind: core.Invalid, Detail: "AWS account service is unavailable"}
	}
	current, e := identity.New(s.store).Get(ctx, userID)
	if e != nil {
		return aws.AccountRow{}, e
	}
	if current.Disabled {
		return aws.AccountRow{}, core.Error{Kind: core.Forbidden, Detail: "account disabled"}
	}
	need := access.View
	if operation == "s3_write" {
		need = access.Edit
	}
	if e = access.NewGrantsRepo(s.store).CheckGlobal(ctx, current, access.AwsS3, need, "S3 feature access required"); e != nil {
		return aws.AccountRow{}, e
	}
	if e = aws.CheckAccount(ctx, s.store, current, accountID, operation, &bucket); e != nil {
		return aws.AccountRow{}, e
	}
	return s.aws.Repo.Get(ctx, accountID)
}
func (s *Service) PresignURL(ctx context.Context, user, account string, options aws.S3PresignOptions) (aws.S3SignedURL, error) {
	run, done, e := s.begin(ctx)
	if e != nil {
		return aws.S3SignedURL{}, e
	}
	defer done()
	operation := "s3_read"
	switch options.Method {
	case "GET":
	case "PUT":
		operation = "s3_write"
	default:
		return aws.S3SignedURL{}, core.Error{Kind: core.Invalid, Detail: "presigning supports GET or PUT only"}
	}
	row, e := s.accountFor(run, user, account, options.Bucket, operation)
	if e != nil {
		return aws.S3SignedURL{}, e
	}
	return s.aws.PresignURL(run, row, options)
}

// S3Object selects an existing configured account; credentials remain in its
// actual SecretStore. No key material is present in this transfer request.
type S3Object struct {
	AccountID, Bucket, Key string
	Region                 *string
	PathStyle              bool
	Headers                map[string]string
	ExpiresIn              uint64
}

func (o S3Object) presign(method string) aws.S3PresignOptions {
	return aws.S3PresignOptions{Method: method, Bucket: o.Bucket, Key: o.Key, Region: o.Region, PathStyle: o.PathStyle, Headers: o.Headers, ExpiresIn: o.ExpiresIn}
}
func (s *Service) openS3(ctx context.Context, user string, object S3Object) (io.ReadCloser, error) {
	row, e := s.accountFor(ctx, user, object.AccountID, object.Bucket, "s3_read")
	if e != nil {
		return nil, e
	}
	signed, e := s.aws.PresignURL(ctx, row, object.presign("GET"))
	if e != nil {
		return nil, e
	}
	dl, e := s.accountURLs.Download(ctx, signed)
	if e != nil {
		return nil, e
	}
	guarded, e := guardBody(ctx, dl.Body, func(run context.Context) error {
		_, e := s.accountFor(run, user, object.AccountID, object.Bucket, "s3_read")
		return e
	})
	if e != nil {
		_ = dl.Body.Close()
		return nil, e
	}
	return guarded, nil
}
func (s *Service) ImportS3(ctx context.Context, connection, user string, req rawtransfer.RawImportRequest, source S3Object, confirm bool) (rawtransfer.RawResult, error) {
	run, done, e := s.begin(ctx)
	if e != nil {
		return rawtransfer.RawResult{}, e
	}
	defer done()
	bodyCtx, cancel := context.WithCancel(run)
	body := &lazyURLBody{ctx: bodyCtx, cancel: cancel, open: func(ctx context.Context) (io.ReadCloser, error) {
		body, e := s.openS3(ctx, user, source)
		if e != nil {
			return nil, e
		}
		return &boundedArtifactSource{ReadCloser: body, maximum: uint64(s.spools.maximum)}, nil
	}}
	defer body.Close()
	return s.db.RawImport(run, connection, user, req, body, confirm)
}

// S3UploadMode is explicit: the CLI may use managed multipart, whereas a
// presigned URL authorizes exactly one PUT. Neither mode silently substitutes
// for the other when credentials, endpoint or multipart capabilities differ.
type S3UploadMode string

const (
	S3PresignedPUT S3UploadMode = "presigned-put"
	S3CLIManaged   S3UploadMode = "cli-managed"
)

type S3Destination struct {
	S3Object
	Mode        S3UploadMode
	Overwrite   bool
	ContentType *string
}
type S3UploadResult struct {
	Mode  S3UploadMode `json:"mode"`
	Bytes uint64       `json:"bytes"`
	ETag  string       `json:"etag,omitempty"`
}

func (s *Service) ExportS3(ctx context.Context, connection, user string, req rawtransfer.RawExportRequest, destination S3Destination) (rawtransfer.RawResult, S3UploadResult, error) {
	run, done, e := s.begin(ctx)
	if e != nil {
		return rawtransfer.RawResult{}, S3UploadResult{}, e
	}
	defer done()
	if destination.Mode != S3PresignedPUT && destination.Mode != S3CLIManaged {
		return rawtransfer.RawResult{}, S3UploadResult{}, core.Error{Kind: core.Invalid, Detail: "select presigned-put or cli-managed S3 upload mode"}
	}
	// No credentials or destination side effects precede DB authorization.
	if e = s.authorizeExport(run, connection, user, req); e != nil {
		return rawtransfer.RawResult{}, S3UploadResult{}, e
	}
	row, e := s.accountFor(run, user, destination.AccountID, destination.Bucket, "s3_write")
	if e != nil {
		return rawtransfer.RawResult{}, S3UploadResult{}, e
	}
	if !destination.Overwrite {
		exists, e := s.aws.S3ObjectExists(run, row, destination.Bucket, destination.Key, destination.Region)
		if e != nil {
			return rawtransfer.RawResult{}, S3UploadResult{}, e
		}
		if exists {
			return rawtransfer.RawResult{}, S3UploadResult{}, core.Error{Kind: core.Conflict, Detail: "object already exists"}
		}
	}
	spool, result, e := s.exportSpool(run, connection, user, req)
	if e != nil {
		return result, S3UploadResult{}, e
	}
	defer spool.Close()
	authorize := func(ctx context.Context) error {
		_, e := s.accountFor(ctx, user, destination.AccountID, destination.Bucket, "s3_write")
		return e
	}
	uploaded, e := s.publishSpool(run, connection, user, req, spool, authorize, func(ctx context.Context, body io.ReadCloser, length uint64) (URLUploadResult, error) {
		// Reload the actual row before credential resolution, including after a long
		// query. Account policy is rechecked throughout publication by the lease.
		current, e := s.accountFor(ctx, user, destination.AccountID, destination.Bucket, "s3_write")
		if e != nil {
			return URLUploadResult{}, e
		}
		if destination.Mode == S3CLIManaged {
			count, e := s.aws.UploadS3CLIArtifact(ctx, current, destination.Bucket, destination.Key, body, length, destination.ContentType, destination.Region, destination.PathStyle, !destination.Overwrite)
			return URLUploadResult{Bytes: count}, e
		}

		// S3 single PUT has a 5 GB service limit; larger configured spools require
		// explicit CLI managed multipart mode, never an automatic transport switch.
		if length > 5_000_000_000 {
			return URLUploadResult{}, core.Error{Kind: core.Invalid, Detail: "S3 single PUT exceeds 5 GB; select cli-managed multipart mode"}
		}
		opts := destination.S3Object.presign("PUT")
		opts.Headers = make(map[string]string, len(destination.Headers)+3)
		for key, value := range destination.Headers {
			if !destination.Overwrite && strings.EqualFold(key, "if-none-match") {
				continue
			}
			opts.Headers[key] = value
		}
		if !destination.Overwrite {
			// HEAD is only an early refusal: an object can appear while the
			// query runs. Bind no-overwrite atomically to the signed S3 PUT.
			opts.Headers["if-none-match"] = "*"
		}
		opts.Headers["content-length"] = strconv.FormatUint(length, 10)
		if destination.ContentType != nil {
			opts.Headers["content-type"] = *destination.ContentType
		}
		signed, e := s.aws.PresignURL(ctx, current, opts)
		if e != nil {
			return URLUploadResult{}, e
		}
		return s.accountURLs.Upload(ctx, signed, body, length)
	})
	return result, S3UploadResult{Mode: destination.Mode, Bytes: uploaded.Bytes, ETag: uploaded.ETag}, e
}

// S3Source selects the data plane explicitly and carries the configured byte
// budget. CLI completion uses the additive status-aware AWS transfer stream.
type S3DownloadMode string

const (
	S3PresignedGET S3DownloadMode = "presigned-get"
	S3CLIDownload  S3DownloadMode = "cli-managed"
)

type S3Source struct {
	S3Object
	Mode     S3DownloadMode
	MaxBytes uint64
}

func (s *Service) openS3Source(ctx context.Context, user string, source S3Source) (io.ReadCloser, error) {
	if source.MaxBytes == 0 {
		return nil, core.Error{Kind: core.Invalid, Detail: "a positive transfer byte limit is required"}
	}
	var body io.ReadCloser
	switch source.Mode {
	case S3PresignedGET:
		var e error
		body, e = s.openS3(ctx, user, source.S3Object)
		if e != nil {
			return nil, e
		}
	case S3CLIDownload:
		row, e := s.accountFor(ctx, user, source.AccountID, source.Bucket, "s3_read")
		if e != nil {
			return nil, e
		}
		dl, e := s.aws.DownloadS3Transfer(ctx, row, source.Bucket, source.Key, source.Region, source.MaxBytes)
		if e != nil {
			return nil, e
		}
		body, e = guardBody(ctx, dl.Body, func(run context.Context) error {
			_, e := s.accountFor(run, user, source.AccountID, source.Bucket, "s3_read")
			return e
		})
		if e != nil {
			_ = dl.Body.Close()
			return nil, e
		}
	default:
		return nil, core.Error{Kind: core.Invalid, Detail: "select presigned-get or cli-managed S3 download mode"}
	}
	return &boundedArtifactSource{ReadCloser: body, maximum: source.MaxBytes}, nil
}

// Do not use LimitReader: its normal EOF would turn an oversized object into a
// successful truncated INSERT. Probe one byte beyond the configured budget.
type boundedArtifactSource struct {
	io.ReadCloser
	maximum, read uint64
	failure       error
}

func (b *boundedArtifactSource) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if b.failure != nil {
		return 0, b.failure
	}
	remaining := b.maximum - b.read
	if remaining < uint64(len(p)) {
		p = p[:int(remaining)+1]
	}
	n, e := b.ReadCloser.Read(p)
	if uint64(n) > remaining {
		b.read = b.maximum
		b.failure = core.Error{Kind: core.PayloadTooLarge, Detail: "source exceeds transfer byte limit"}
		return int(remaining), b.failure
	}
	b.read += uint64(n)
	return n, e
}
func (s *Service) ImportS3Source(ctx context.Context, connection, user string, req rawtransfer.RawImportRequest, source S3Source, confirm bool) (rawtransfer.RawResult, error) {
	run, done, e := s.begin(ctx)
	if e != nil {
		return rawtransfer.RawResult{}, e
	}
	defer done()
	bodyCtx, cancel := context.WithCancel(run)
	body := &lazyURLBody{ctx: bodyCtx, cancel: cancel, open: func(ctx context.Context) (io.ReadCloser, error) { return s.openS3Source(ctx, user, source) }}
	defer body.Close()
	return s.db.RawImport(run, connection, user, req, body, confirm)
}
