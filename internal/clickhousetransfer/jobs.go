package clickhousetransfer

import (
	"context"
	"errors"
	"io"
	"regexp"
	"sync"
	"sync/atomic"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/aws"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/dbdrivers/rawtransfer"
	"otto/internal/identity"
	"otto/internal/redact"
)

// LiveAuthorization must resolve the original credential and central route
// policy using the supplied live context. It is never serialized or replaced by
// a default allow callback. The host owns actual authentication composition.
type LiveAuthorization func(context.Context) error
type JobState string

const (
	JobPending   JobState = "pending"
	JobRunning   JobState = "running"
	JobSucceeded JobState = "succeeded"
	JobFailed    JobState = "failed"
	JobCanceled  JobState = "canceled"
)

type Job struct {
	ID                    string           `json:"id"`
	ConnectionID          string           `json:"connection_id"`
	Direction             string           `json:"direction"`
	Format                string           `json:"format"`
	State                 JobState         `json:"state"`
	Stage                 string           `json:"stage"`
	ProcessedBytes        uint64           `json:"processed_bytes"`
	Rows                  *uint64          `json:"rows,omitempty"`
	CreatedAt             chronotime.Time  `json:"created_at"`
	StartedAt             *chronotime.Time `json:"started_at,omitempty"`
	FinishedAt            *chronotime.Time `json:"finished_at,omitempty"`
	Error                 *string          `json:"error,omitempty"`
	MayHavePartialEffects bool             `json:"may_have_partial_effects"`
}
type jobResource struct {
	account, bucket, operation string
}
type jobEntry struct {
	resource        *jobResource
	mu              sync.Mutex
	job             Job
	owner, database string
	cancel          context.CancelFunc
	done            chan struct{}
	cancelRequested bool
}

func cloneJob(j Job) Job {
	if j.Rows != nil {
		v := *j.Rows
		j.Rows = &v
	}
	if j.StartedAt != nil {
		v := *j.StartedAt
		j.StartedAt = &v
	}
	if j.FinishedAt != nil {
		v := *j.FinishedAt
		j.FinishedAt = &v
	}
	if j.Error != nil {
		v := *j.Error
		j.Error = &v
	}
	return j
}
func (e *jobEntry) snapshot() Job { e.mu.Lock(); defer e.mu.Unlock(); return cloneJob(e.job) }
func terminal(state JobState) bool {
	return state == JobSucceeded || state == JobFailed || state == JobCanceled
}
func (s *Service) authorizeJob(ctx context.Context, user, connection, database, direction string) error {
	current, e := identity.New(s.store).Get(ctx, user)
	if e != nil {
		return e
	}
	if current.Disabled {
		return core.Error{Kind: core.Forbidden, Detail: "account disabled"}
	}
	if e = access.NewGrantsRepo(s.store).CheckGlobal(ctx, current, access.Database, access.View, "Database feature access required"); e != nil {
		return e
	}
	operation := "db_export"
	if direction == "import" {
		operation = "db_data"
	}
	node := "db:" + database
	return s.db.Authorize(ctx, connection, user, &node, operation)
}
func (s *Service) GetJob(ctx context.Context, user, id string) (Job, error) {
	s.mu.Lock()
	entry := s.jobs[id]
	s.mu.Unlock()
	if entry == nil || entry.owner != user {
		return Job{}, core.Error{Kind: core.NotFound, Detail: "transfer job"}
	}
	job := entry.snapshot()
	if e := s.authorizeJob(ctx, user, job.ConnectionID, entry.database, job.Direction); e != nil {
		return Job{}, e
	}
	if e := s.authorizeJobResource(ctx, user, entry.resource); e != nil {
		return Job{}, e
	}
	return job, nil
}
func (s *Service) CancelJob(ctx context.Context, user, id string) (Job, error) {
	job, e := s.GetJob(ctx, user, id)
	if e != nil {
		return Job{}, e
	}
	s.mu.Lock()
	entry := s.jobs[id]
	s.mu.Unlock()
	if entry == nil {
		return Job{}, core.Error{Kind: core.NotFound, Detail: "transfer job"}
	}
	entry.mu.Lock()
	if !terminal(entry.job.State) {
		entry.cancelRequested = true
		entry.cancel()
	}
	entry.mu.Unlock()
	select {
	case <-entry.done:
		return entry.snapshot(), nil
	case <-ctx.Done():
		return job, ctx.Err()
	}
}

type progressKey struct{}
type progressUpdate struct {
	stage string
	bytes uint64
}

func report(ctx context.Context, stage string, bytes uint64) {
	if update, ok := ctx.Value(progressKey{}).(func(progressUpdate)); ok {
		update(progressUpdate{stage: stage, bytes: bytes})
	}
}

var secretURL = regexp.MustCompile(`(?i)https?://[^\s"'<>]+`)
var secretAssignment = regexp.MustCompile(`(?i)(x-amz-(?:signature|security-token|credential)|x-goog-(?:signature|credential)|awsaccesskeyid|access_token|secret_access_key|authorization)(\s*[:=]\s*)([^\s,;]+)`)

func safeJobError(e error) string {
	text := secretURL.ReplaceAllString(e.Error(), "[redacted-url]")
	text = secretAssignment.ReplaceAllString(text, "${1}${2}[redacted]")
	return redact.RedactText(text).Value
}

// A credential lease feeds a blocking pipe through the actual shared stream
// guard. Its idle timing and cancellation join are therefore shared with source
// guarded streams, even while a query is connecting or producing no bytes.
type credentialLease struct {
	writer   *io.PipeWriter
	guard    io.ReadCloser
	done     chan struct{}
	cancel   context.CancelFunc
	stopping atomic.Bool
	mu       sync.Mutex
	failure  error
}

func watchCredential(ctx context.Context, authorize LiveAuthorization, cancel context.CancelFunc) (*credentialLease, error) {
	reader, writer := io.Pipe()
	guard, e := guardBody(ctx, reader, authorize)
	if e != nil {
		reader.Close()
		writer.Close()
		return nil, e
	}
	lease := &credentialLease{writer: writer, guard: guard, done: make(chan struct{}), cancel: cancel}
	go func() {
		defer close(lease.done)
		_, e := io.Copy(io.Discard, guard)
		if e != nil && !lease.stopping.Load() {
			lease.mu.Lock()
			lease.failure = e
			lease.mu.Unlock()
			cancel()
		}
	}()
	return lease, nil
}
func (l *credentialLease) stop() error {
	l.stopping.Store(true)
	_ = l.writer.Close()
	_ = l.guard.Close()
	<-l.done
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.failure
}
func (s *Service) startJob(ctx context.Context, connection, user, database, direction, format string, authorize LiveAuthorization, resource *jobResource, execute func(context.Context) (rawtransfer.RawResult, error)) (Job, error) {
	if authorize == nil {
		return Job{}, core.Error{Kind: core.Invalid, Detail: "live credential authorization is required for transfer jobs"}
	}
	if e := authorize(ctx); e != nil {
		return Job{}, e
	}
	if e := s.authorizeJob(ctx, user, connection, database, direction); e != nil {
		return Job{}, e
	}
	if e := s.authorizeJobResource(ctx, user, resource); e != nil {
		return Job{}, e
	}
	original := authorize
	authorize = func(ctx context.Context) error {
		if e := original(ctx); e != nil {
			return e
		}
		return s.authorizeJobResource(ctx, user, resource)
	}
	run, release, e := s.begin(auth.CarryRequestCredential(ctx, s.ctx))
	if e != nil {
		return Job{}, e
	}
	run, cancel := context.WithCancel(run)
	entry := &jobEntry{resource: resource, owner: user, database: database, cancel: cancel, done: make(chan struct{}), job: Job{ID: core.NewID(), ConnectionID: connection, Direction: direction, Format: format, State: JobPending, Stage: "queued", CreatedAt: chronotime.Now()}}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		cancel()
		release()
		return Job{}, errors.New("transfer service is closed")
	}
	if len(s.jobs) >= s.maximumJobs {
		var oldest *jobEntry
		for _, candidate := range s.jobs {
			j := candidate.snapshot()
			if terminal(j.State) && (oldest == nil || j.CreatedAt.Before(oldest.job.CreatedAt)) {
				oldest = candidate
			}
		}
		if oldest != nil {
			delete(s.jobs, oldest.job.ID)
		}
	}
	if len(s.jobs) >= s.maximumJobs {
		s.mu.Unlock()
		cancel()
		release()
		return Job{}, core.Error{Kind: core.Conflict, Detail: "too many active transfer jobs"}
	}
	s.jobs[entry.job.ID] = entry
	s.mu.Unlock()
	go func() {
		defer release()
		defer cancel()
		defer close(entry.done)
		watch, e := watchCredential(run, authorize, cancel)
		result := rawtransfer.RawResult{}
		if e == nil {
			select {
			case s.jobSlots <- struct{}{}:
				defer func() { <-s.jobSlots }()
				entry.mu.Lock()
				now := chronotime.Now()
				entry.job.StartedAt = &now
				entry.job.State = JobRunning
				entry.job.Stage = "running"
				entry.mu.Unlock()
				observed := context.WithValue(run, progressKey{}, func(p progressUpdate) {
					entry.mu.Lock()
					if p.stage != entry.job.Stage {
						entry.job.ProcessedBytes = 0
						entry.job.Stage = p.stage
					}
					entry.job.ProcessedBytes += p.bytes
					entry.mu.Unlock()
				})
				result, e = execute(observed)
				if e == nil {
					e = authorize(run)
				}
			case <-run.Done():
				e = run.Err()
			}
			if refused := watch.stop(); refused != nil {
				e = refused
			}
		}
		entry.mu.Lock()
		defer entry.mu.Unlock()
		now := chronotime.Now()
		entry.job.FinishedAt = &now
		entry.job.Stage = "finished"
		if result.Rows != nil {
			v := *result.Rows
			entry.job.Rows = &v
		}
		if result.Bytes != nil {
			entry.job.ProcessedBytes = *result.Bytes
		}
		entry.job.State = JobSucceeded
		if e != nil {
			entry.job.State = JobFailed
			message := safeJobError(e)
			entry.job.Error = &message
			entry.job.MayHavePartialEffects = entry.job.StartedAt != nil
		}
		if entry.cancelRequested || s.ctx.Err() != nil {
			entry.job.State = JobCanceled
		}
	}()
	return entry.snapshot(), nil
}
func cloneRawOptions(o rawtransfer.RawOptions) rawtransfer.RawOptions {
	if o.Settings != nil {
		copy := map[string]string{}
		for k, v := range o.Settings {
			copy[k] = v
		}
		o.Settings = copy
	}
	return o
}
func (s *Service) StartExportURL(ctx context.Context, connection, user string, req rawtransfer.RawExportRequest, destination aws.S3SignedURL, authorize LiveAuthorization) (Job, error) {
	req.Options = cloneRawOptions(req.Options)
	destination = cloneURL(destination)
	return s.startJob(ctx, connection, user, req.Database, "export", req.Options.Format, authorize, nil, func(run context.Context) (rawtransfer.RawResult, error) {
		result, _, e := s.ExportURL(run, connection, user, req, destination)
		return result, e
	})
}
func (s *Service) StartImportURL(ctx context.Context, connection, user string, req rawtransfer.RawImportRequest, source aws.S3SignedURL, confirm bool, authorize LiveAuthorization) (Job, error) {
	req.Options = cloneRawOptions(req.Options)
	req.Columns = append([]string(nil), req.Columns...)
	source = cloneURL(source)
	return s.startJob(ctx, connection, user, req.Database, "import", req.Options.Format, authorize, nil, func(run context.Context) (rawtransfer.RawResult, error) {
		return s.ImportURL(run, connection, user, req, source, confirm)
	})
}
func (s *Service) StartImportS3(ctx context.Context, connection, user string, req rawtransfer.RawImportRequest, source S3Object, confirm bool, authorize LiveAuthorization) (Job, error) {
	req.Options = cloneRawOptions(req.Options)
	req.Columns = append([]string(nil), req.Columns...)
	source.Headers = cloneURL(aws.S3SignedURL{Headers: source.Headers}).Headers
	if source.Region != nil {
		v := *source.Region
		source.Region = &v
	}
	return s.startJob(ctx, connection, user, req.Database, "import", req.Options.Format, authorize, &jobResource{account: source.AccountID, bucket: source.Bucket, operation: "s3_read"}, func(run context.Context) (rawtransfer.RawResult, error) {
		return s.ImportS3(run, connection, user, req, source, confirm)
	})
}

func (s *Service) authorizeJobResource(ctx context.Context, user string, resource *jobResource) error {
	if resource == nil {
		return nil
	}
	_, e := s.accountFor(ctx, user, resource.account, resource.bucket, resource.operation)
	return e
}
func cloneS3Object(o S3Object) S3Object {
	o.Headers = cloneURL(aws.S3SignedURL{Headers: o.Headers}).Headers
	if o.Region != nil {
		v := *o.Region
		o.Region = &v
	}
	return o
}
func (s *Service) StartExportS3(ctx context.Context, connection, user string, req rawtransfer.RawExportRequest, destination S3Destination, authorize LiveAuthorization) (Job, error) {
	req.Options = cloneRawOptions(req.Options)
	destination.S3Object = cloneS3Object(destination.S3Object)
	if destination.ContentType != nil {
		v := *destination.ContentType
		destination.ContentType = &v
	}
	return s.startJob(ctx, connection, user, req.Database, "export", req.Options.Format, authorize, &jobResource{account: destination.AccountID, bucket: destination.Bucket, operation: "s3_write"}, func(run context.Context) (rawtransfer.RawResult, error) {
		result, _, e := s.ExportS3(run, connection, user, req, destination)
		return result, e
	})
}

func (s *Service) StartImportS3Source(ctx context.Context, connection, user string, req rawtransfer.RawImportRequest, source S3Source, confirm bool, authorize LiveAuthorization) (Job, error) {
	req.Options = cloneRawOptions(req.Options)
	req.Columns = append([]string(nil), req.Columns...)
	source.S3Object = cloneS3Object(source.S3Object)
	return s.startJob(ctx, connection, user, req.Database, "import", req.Options.Format, authorize, &jobResource{account: source.AccountID, bucket: source.Bucket, operation: "s3_read"}, func(run context.Context) (rawtransfer.RawResult, error) {
		return s.ImportS3Source(run, connection, user, req, source, confirm)
	})
}
