package aws

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"otto/internal/aws/install"
	"otto/internal/awsenv"
	"otto/internal/chronotime"
	"otto/internal/core"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
)

type S3Download struct {
	Head S3Head
	Body io.ReadCloser
}
type cappedChildBody struct {
	cmd       *exec.Cmd
	stdout    io.ReadCloser
	cap, sent uint64
	pending   []byte
	cancel    context.CancelFunc
	once      sync.Once
	closed    atomic.Bool
	done      chan struct{}
}

func newCappedChildBody(cmd *exec.Cmd, stdout io.ReadCloser, cap uint64, cancel context.CancelFunc) *cappedChildBody {
	return &cappedChildBody{cmd: cmd, stdout: stdout, cap: cap, cancel: cancel, done: make(chan struct{})}
}
func (b *cappedChildBody) Close() error {
	b.once.Do(func() {
		b.closed.Store(true)
		b.cancel()
		if b.cmd.Process != nil {
			_ = b.cmd.Process.Kill()
		}
		_ = b.stdout.Close()
		_ = b.cmd.Wait()
		close(b.done)
	})
	return nil
}
func (b *cappedChildBody) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if b.closed.Load() {
		return 0, io.EOF
	}
	if len(b.pending) > 0 {
		n := copy(p, b.pending)
		b.pending = b.pending[n:]
		return n, nil
	}
	chunk := make([]byte, 64*1024)
	n, e := b.stdout.Read(chunk)
	if n == 0 {
		_ = b.Close()
		return 0, io.EOF
	}
	b.sent += uint64(n)
	if b.sent > b.cap {
		_ = b.Close()
		return 0, fmt.Errorf("object grew past the %d-byte cap during the transfer", b.cap)
	}
	copied := copy(p, chunk[:n])
	if copied < n {
		b.pending = chunk[copied:n]
	}
	if e != nil && copied == 0 {
		_ = b.Close()
		return 0, io.EOF
	}
	return copied, nil
}
func (s *Service) childCommand(ctx context.Context, bin string, args []string, env [][2]string) (*exec.Cmd, error) {
	base := s.runner.baseEnv
	if base == nil {
		base = os.Environ()
	}
	childEnv := awsenv.ApplyInherited(base, env)
	resolved, e := install.ResolveProgram(bin, childEnv)
	if e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("spawn aws s3 cp: %v", e)}
	}
	cmd := exec.CommandContext(ctx, resolved, args...)
	cmd.Env = childEnv
	cmd.WaitDelay = time.Second
	return cmd, nil
}
func (s *Service) DownloadS3(ctx context.Context, a AccountRow, bucket, key string, region *string, inline bool) (S3Download, error) {
	return s.DownloadS3WithCap(ctx, a, bucket, key, region, inline, nil)
}

// DownloadS3WithCap checks object metadata before starting the body transfer.
func (s *Service) DownloadS3WithCap(ctx context.Context, a AccountRow, bucket, key string, region *string, inline bool, maxBytes *uint64) (S3Download, error) {
	head, e := s.HeadS3(ctx, a, bucket, key, region)
	if e != nil {
		return S3Download{}, e
	}
	cap := S3DownloadCap
	if inline {
		cap = S3InlinePreviewCap
		if head.Size > cap {
			return S3Download{}, core.Error{Kind: core.PayloadTooLarge, Detail: fmt.Sprintf("object is %.1f MB; in-app preview is capped at %d MB — use Download instead", float64(head.Size)/1048576, S3InlinePreviewCap/1048576)}
		}
	} else if maxBytes != nil {
		cap = min(max(*maxBytes, 1), S3DownloadCap)
	}
	if head.Size > cap {
		detail := fmt.Sprintf("object is %d bytes; the in-app download cap is 2 GiB — use the CLI", head.Size)
		if cap < S3DownloadCap {
			detail = fmt.Sprintf("object is %.1f MB; the in-browser download cap is %.0f MB — use Download to folder or a presigned link", float64(head.Size)/1048576, float64(cap)/1048576)
		}
		return S3Download{}, core.Error{Kind: core.PayloadTooLarge, Detail: detail}
	}
	bin, e := s.binary()
	if e != nil {
		return S3Download{}, e
	}
	env, e := s.EnvFor(ctx, a, region)
	if e != nil {
		return S3Download{}, e
	}
	childCtx, cancel := context.WithCancel(ctx)
	cmd, e := s.childCommand(childCtx, bin, []string{"s3", "cp", "s3://" + bucket + "/" + key, "-", "--no-progress"}, env)
	if e != nil {
		cancel()
		return S3Download{}, e
	}
	stdout, e := cmd.StdoutPipe()
	if e != nil {
		cancel()
		return S3Download{}, internal(e)
	}
	if e = cmd.Start(); e != nil {
		cancel()
		_ = stdout.Close()
		return S3Download{}, core.Error{Kind: core.Internal, Detail: "spawn aws s3 cp: " + e.Error()}
	}
	body := newCappedChildBody(cmd, stdout, cap, cancel)
	go func() {
		select {
		case <-ctx.Done():
			_ = body.Close()
		case <-body.done:
		}
	}()
	s.Repo.TouchUsed(ctx, a.ID)
	return S3Download{head, body}, nil
}
func uploadContentType(ct *string) *string {
	v := trimmed(ct)
	if v == nil || len(*v) > 255 || strings.ContainsFunc(*v, unicode.IsControl) {
		return nil
	}
	return v
}
func (s *Service) UploadS3File(ctx context.Context, a AccountRow, bucket, key, path string, contentType, region *string) error {
	if e := ValidateS3Bucket(bucket); e != nil {
		return e
	}
	if e := ValidateS3Key(key); e != nil {
		return e
	}
	if strings.HasSuffix(key, "/") {
		return invalid("the object key ends with '/' — add a file name")
	}
	args := []string{"s3", "cp", path, "s3://" + bucket + "/" + key, "--no-progress"}
	if ct := uploadContentType(contentType); ct != nil {
		args = append(args, "--content-type", *ct)
	}
	_, e := s.RunWith(WithLane(ctx, Stream), a, region, args, S3UploadTimeout, nil)
	return e
}

type firstBytes struct {
	buf bytes.Buffer
	cap int
}

func (b *firstBytes) Write(p []byte) (int, error) {
	n := len(p)
	left := b.cap - b.buf.Len()
	if left > 0 {
		if left > len(p) {
			left = len(p)
		}
		_, _ = b.buf.Write(p[:left])
	}
	return n, nil
}

// UploadS3Stream retains the original CLI/account transport semantics, but
// records the exact multipart identity instead of guessing from key and time.
func (s *Service) UploadS3Stream(ctx context.Context, a AccountRow, bucket, key string, body io.ReadCloser, length uint64, contentType, region *string) (sent uint64, err error) {
	// The console's known-length path is bounded at5GiB; larger additive
	// service callers keep their existing artifact/file transport semantics.
	if length <= S3UploadCap {
		return s.uploadS3CLIWithPayload(ctx, a, bucket, key, body, length, contentType, region, nil, false, true)
	}
	return s.uploadS3CLI(ctx, a, bucket, key, body, length, contentType, region, nil, false)
}

// OrphanS3UploadIDs returns legacy administrative candidates, not ownership
// proof. Foreground uploads never use this key/time heuristic for cleanup.
func OrphanS3UploadIDs(v any, key string, since chronotime.Time) []string {
	out := []string{}
	for _, u := range array(mapField(v, "Uploads")) {
		if k, ok := text(u, "Key"); !ok || k != key {
			continue
		}
		raw, ok := text(u, "Initiated")
		if !ok {
			continue
		}
		at, e := chronotime.ParseRFC3339(raw)
		if e != nil || at.Before(since) {
			continue
		}
		if id, ok := text(u, "UploadId"); ok {
			out = append(out, id)
		}
	}
	return out
}
func (s *Service) AbortOrphanS3Uploads(ctx context.Context, bin string, env [][2]string, bucket, key string, since chronotime.Time) (int, error) {
	v, e := s.runner.RunJSON(WithLane(ctx, Background), bin, []string{"s3api", "list-multipart-uploads", "--bucket", bucket, "--prefix", key, "--output", "json"}, env, DefaultTimeout)
	if e != nil {
		return 0, e
	}
	slack, _ := chronotime.DeltaSeconds(-30)
	since, e = since.CheckedAdd(slack)
	if e != nil {
		return 0, internal(e)
	}
	ids := OrphanS3UploadIDs(v, key, since)
	for _, id := range ids {
		if _, e := s.runner.Run(WithLane(ctx, Background), bin, []string{"s3api", "abort-multipart-upload", "--bucket", bucket, "--key", key, "--upload-id", id, "--output", "json"}, env, DefaultTimeout, nil); e != nil {
			return 0, e
		}
	}
	return len(ids), nil
}
