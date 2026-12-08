package managedartifact

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"otto/internal/ownedcommand"
)

const materializationOutputLimit = 64 << 10

type materializationProcess interface {
	Input() io.WriteCloser
	Output() io.ReadCloser
	ErrorOutput() io.ReadCloser
	Wait(context.Context) error
	Close(context.Context) error
	Joined() bool
}

type materializationStarter func(context.Context, ownedcommand.Command) (materializationProcess, error)
type materializationStream struct{ *ownedcommand.Stream }

func (s materializationStream) Input() io.WriteCloser      { return s.Stdin }
func (s materializationStream) Output() io.ReadCloser      { return s.Stdout }
func (s materializationStream) ErrorOutput() io.ReadCloser { return s.Stderr }

func ownedMaterialization(ctx context.Context, dir, program string) error {
	// Capture no ambient HOME, config or secret-bearing environment. The only
	// executable is the literal owned copy. No shell or PATH lookup is needed.
	executor, err := ownedcommand.NewExecutor(ctx, ownedcommand.ExecutorOptions{
		Environment: []string{"HOME=" + filepath.Join(dir, "home"), "TMPDIR=" + filepath.Join(dir, "tmp"), "LANG=C", "LC_ALL=C"},
		TempDir:     filepath.Join(dir, "tmp"),
	})
	if err != nil {
		return err
	}
	err = probeMaterialization(ctx, program, dir, func(life context.Context, command ownedcommand.Command) (materializationProcess, error) {
		stream, e := executor.StartStream(life, command)
		if e != nil {
			return nil, e
		}
		return materializationStream{stream}, nil
	})
	// probeMaterialization has joined its original stream before returning. Close
	// also joins the executor's lifetime callbacks; neither call drops a lease.
	return errors.Join(err, executor.Close(context.Background()))
}

// probeMaterialization's return is a positive original-child/group and reader
// barrier, including on error. Deadlines cancel work; they cannot abandon it.
func probeMaterialization(parent context.Context, program, dir string, start materializationStarter) error {
	if parent == nil || start == nil || !filepath.IsAbs(program) || !filepath.IsAbs(dir) {
		return errors.New("materialization probe requires a lifetime and literal owned paths")
	}
	if err := parent.Err(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	child, err := start(ctx, ownedcommand.Command{Program: program, Args: []string{"--version"}, Dir: dir})
	if err != nil {
		return err
	}
	if child == nil {
		return errors.New("materialization starter returned no original owner")
	}
	var first error
	if child.Input() == nil || child.Output() == nil || child.ErrorOutput() == nil {
		first = errors.New("materialization owner has incomplete stdio")
		cancel()
	} else if err := child.Input().Close(); err != nil {
		first = err
		cancel()
	}
	results := make(chan error, 2)
	readers := 0
	for _, reader := range []io.ReadCloser{child.Output(), child.ErrorOutput()} {
		if reader == nil {
			continue
		}
		readers++
		go func(reader io.ReadCloser) {
			// Read at most limit+1 bytes, even if a corrupt executable floods output.
			// Oversize cancels the same stream owner, which closes blocked pipe reads.
			data, e := io.ReadAll(io.LimitReader(reader, materializationOutputLimit+1))
			if len(data) > materializationOutputLimit {
				e = errors.Join(e, fmt.Errorf("materialization output exceeds %d bytes", materializationOutputLimit))
			}
			if e != nil {
				cancel()
			}
			results <- e
		}(reader)
	}
	waitErr := child.Wait(context.Background())
	if waitErr != nil {
		cancel()
	}
	// On natural exit strict group quiescence precedes Wait, so both pipes reach
	// EOF. On cancellation the stream closes them. Do not close away queued output
	// before readers have consumed it and enforced the bound.
	for i := 0; i < readers; i++ {
		first = errors.Join(first, <-results)
	}
	first = errors.Join(first, waitErr)
	delay := 10 * time.Millisecond
	for {
		closeErr := child.Close(context.Background())
		if first == nil && closeErr != nil {
			first = closeErr
		}
		if child.Joined() {
			break
		}
		// Preserve the original owner and borrowed job on this same stack. No saved
		// PID/controller reconstruction or cleanup after an unproved Wait is allowed.
		time.Sleep(delay)
		delay = min(2*delay, time.Second)
	}
	return errors.Join(first, ctx.Err())
}
