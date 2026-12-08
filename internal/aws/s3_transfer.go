package aws

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"otto/internal/core"
	"sync"
)

// DownloadS3Transfer is the completion-aware additive transfer seam. Callers
// authorize the account/bucket before resolving credentials and supply a bound.
// The console's frozen DownloadS3 behavior and 2 GiB UI cap remain separate.
func (s *Service) DownloadS3Transfer(ctx context.Context, a AccountRow, bucket, key string, region *string, maxBytes uint64) (S3Download, error) {
	if maxBytes == 0 {
		return S3Download{}, invalid("a positive transfer byte limit is required")
	}
	if err := ValidateS3Bucket(bucket); err != nil {
		return S3Download{}, err
	}
	if err := ValidateS3Key(key); err != nil {
		return S3Download{}, err
	}
	head, err := s.HeadS3(ctx, a, bucket, key, region)
	if err != nil {
		return S3Download{}, err
	}
	if head.Size > maxBytes {
		return S3Download{}, core.Error{Kind: core.PayloadTooLarge, Detail: fmt.Sprintf("object is %d bytes; transfer limit is %d bytes", head.Size, maxBytes)}
	}
	bin, err := s.binary()
	if err != nil {
		return S3Download{}, err
	}
	env, err := s.EnvFor(ctx, a, region)
	if err != nil {
		return S3Download{}, err
	}
	childCtx, cancel := context.WithCancel(ctx)
	cmd, err := s.childCommand(childCtx, bin, []string{"s3", "cp", "s3://" + bucket + "/" + key, "-", "--no-progress"}, env)
	if err != nil {
		cancel()
		return S3Download{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return S3Download{}, internal(err)
	}
	stderr := &firstBytes{cap: 64 * 1024}
	cmd.Stderr = stderr
	if err = cmd.Start(); err != nil {
		cancel()
		_ = stdout.Close()
		return S3Download{}, internal(err)
	}
	body := &transferChildBody{cmd: cmd, stdout: stdout, stderr: stderr, ctx: ctx, cancel: cancel, limit: maxBytes, done: make(chan struct{})}
	go func() {
		select {
		case <-ctx.Done():
			_ = body.Close()
		case <-body.done:
		}
	}()
	s.Repo.TouchUsed(ctx, a.ID)
	return S3Download{Head: head, Body: body}, nil
}

type transferChildBody struct {
	cmd         *exec.Cmd
	stdout      io.ReadCloser
	stderr      *firstBytes
	ctx         context.Context
	cancel      context.CancelFunc
	limit, sent uint64
	once        sync.Once
	done        chan struct{}
	result      error
}

func (b *transferChildBody) wait() error {
	b.once.Do(func() {
		err := b.cmd.Wait()
		if err != nil {
			if b.ctx.Err() != nil {
				b.result = b.ctx.Err()
			} else {
				b.result = ErrorFor(CLIOutput{Status: b.cmd.ProcessState.ExitCode(), Stderr: lossyUTF8(b.stderr.buf.Bytes())})
			}
		}
		b.cancel()
		close(b.done)
	})
	return b.result
}
func (b *transferChildBody) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	select {
	case <-b.done:
		if b.result != nil {
			return 0, b.result
		}
		return 0, io.EOF
	default:
	}
	// Limit each native read even when the consumer passes an enormous buffer.
	if len(p) > 64*1024 {
		p = p[:64*1024]
	}
	n, err := b.stdout.Read(p)
	if uint64(n) > b.limit-b.sent {
		_ = b.Close()
		return 0, fmt.Errorf("object grew past the %d-byte cap during the transfer", b.limit)
	}
	b.sent += uint64(n)
	if err == io.EOF {
		if exitErr := b.wait(); exitErr != nil {
			return n, exitErr
		}
	}
	if err != nil && err != io.EOF {
		_ = b.Close()
	}
	return n, err
}
func (b *transferChildBody) Close() error {
	b.cancel()
	if b.cmd.Process != nil {
		_ = b.cmd.Process.Kill()
	}
	_ = b.stdout.Close()
	return b.wait()
}
