package browserlive

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"otto/internal/chronotime"
	"otto/internal/transcript"
	"strings"
	"time"
)

// DownloadStream keeps a per-chunk deadline without abandoning blocked reader
// goroutines. Implementations must return when Next's context ends.
type DownloadStream interface {
	Next(context.Context) ([]byte, error)
	Close() error
}
type Fetcher interface {
	Open(context.Context, string) (*uint64, DownloadStream, error)
}
type Extractor interface {
	Extract(context.Context, string, string) error
}

// Install preserves an existing installation until a complete archive has
// passed both pinned size and digest checks and extraction has succeeded.
func Install(ctx context.Context, dataDir string, pin Pin, expectedSHA string, fetcher Fetcher, extractor Extractor, progress func(InstallJob)) (exe string, err error) {
	job := NewInstallJob(pin, time.Now())
	emit := func() {
		if progress != nil {
			progress(job)
		}
	}
	emit()
	versionDir := transcript.JoinPath(ChromiumRoot(dataDir), pin.Version)
	if e := os.MkdirAll(versionDir, 0777); e != nil {
		return "", fmt.Errorf("create %s: %w", versionDir, e)
	}
	part := transcript.JoinPath(versionDir, string(pin.Build)+".zip.part")
	staging := transcript.JoinPath(versionDir, string(pin.Build)+".staging")
	defer func() {
		_ = os.Remove(part)
		_ = os.RemoveAll(staging)
		stamp, _ := chronotime.FromTime(time.Now())
		now := stamp.String()
		job.FinishedAt = &now
		if err != nil {
			job.State = InstallFailed
			message := err.Error()
			job.Error = &message
		} else {
			job.State = InstallInstalled
		}
		emit()
	}()
	length, stream, e := fetcher.Open(ctx, pin.URL)
	if e != nil {
		return "", e
	}
	defer stream.Close()
	if length != nil && (*length != pin.Size || *length > MaxInstallDownloadBytes) {
		return "", fmt.Errorf("unexpected archive size %d (pinned %d)", *length, pin.Size)
	}
	file, e := os.Create(part)
	if e != nil {
		return "", fmt.Errorf("create %s: %w", part, e)
	}
	defer file.Close()
	hash := sha256.New()
	lastTick := time.Now()
	for {
		chunkCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		chunk, e := stream.Next(chunkCtx)
		expired := chunkCtx.Err()
		cancel()
		if e != nil {
			if expired == context.DeadlineExceeded && ctx.Err() == nil {
				return "", fmt.Errorf("download stalled (no data for 60s)")
			}
			return "", fmt.Errorf("download interrupted: %w", e)
		}
		if chunk == nil {
			break
		}
		if uint64(len(chunk)) > pin.Size-job.ReceivedBytes || uint64(len(chunk)) > MaxInstallDownloadBytes-job.ReceivedBytes {
			return "", fmt.Errorf("archive is larger than the pinned size")
		}
		job.ReceivedBytes += uint64(len(chunk))
		_, _ = hash.Write(chunk)
		if _, e = file.Write(chunk); e != nil {
			return "", fmt.Errorf("write archive: %w", e)
		}
		if time.Since(lastTick) >= InstallProgressEvery {
			lastTick = time.Now()
			emit()
		}
	}
	if e = file.Close(); e != nil {
		return "", fmt.Errorf("flush archive: %w", e)
	}
	emit()
	job.State = InstallVerifying
	emit()
	if job.ReceivedBytes != pin.Size {
		return "", fmt.Errorf("archive is truncated (%d of %d bytes)", job.ReceivedBytes, pin.Size)
	}
	digest := hex.EncodeToString(hash.Sum(nil))
	if !strings.EqualFold(digest, expectedSHA) {
		return "", fmt.Errorf("checksum mismatch — the download does not match the pinned sha256")
	}
	job.State = InstallExtracting
	emit()
	_ = os.RemoveAll(staging)
	if e = extractor.Extract(ctx, part, staging); e != nil {
		return "", e
	}
	info, e := os.Stat(transcript.JoinPath(staging, pin.Exe))
	if e != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("archive does not contain the expected executable")
	}
	if e = os.WriteFile(transcript.JoinPath(staging, InstalledMarker), []byte(digest), 0666); e != nil {
		return "", fmt.Errorf("write install marker: %w", e)
	}
	finalDir := BuildDirectory(dataDir, pin)
	_ = os.RemoveAll(finalDir)
	if e = os.Rename(staging, finalDir); e != nil {
		return "", fmt.Errorf("move build into place: %w", e)
	}
	return ManagedExecutable(dataDir, pin), nil
}
