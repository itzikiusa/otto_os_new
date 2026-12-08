package aws

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"otto/internal/core"
	"otto/internal/redact"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

const KeepS3Finished = 15 * time.Minute

type S3DownloadToRequest struct {
	Key      string  `json:"key"`
	LocalDir string  `json:"local_dir"`
	Region   *string `json:"region"`
}
type DownloadState string

const (
	DownloadRunning   DownloadState = "running"
	DownloadCompleted DownloadState = "completed"
	DownloadFailed    DownloadState = "failed"
	DownloadCancelled DownloadState = "cancelled"
)

type S3DownloadJob struct {
	ID        string        `json:"id"`
	Bucket    string        `json:"bucket"`
	Key       string        `json:"key"`
	LocalPath string        `json:"local_path"`
	State     DownloadState `json:"state"`
	Bytes     uint64        `json:"bytes"`
	Total     uint64        `json:"total"`
	Error     *string       `json:"error,omitempty"`
}
type downloadEntry struct {
	account   string
	job       S3DownloadJob
	bytes     atomic.Uint64
	cancel    context.CancelFunc
	done      chan struct{}
	part      string
	finished  time.Time
	cancelled bool
	placing   bool
}

func S3LocalName(key string) string {
	base := QueueName(key)
	clean := strings.Map(func(c rune) rune {
		if unicode.IsControl(c) || strings.ContainsRune("/\\:", c) {
			return -1
		}
		return c
	}, base)
	clean = strings.TrimSpace(clean)
	if clean == "" || strings.Trim(clean, ".") == "" {
		return "download"
	}
	dots := len(clean) - len(strings.TrimLeft(clean, "."))
	clean = strings.Repeat("_", dots) + clean[dots:]
	if len(clean) <= 200 {
		return clean
	}
	ext := ""
	if n := strings.LastIndexByte(clean, '.'); n > 0 && len(clean)-n <= 16 {
		ext = clean[n:]
	}
	end := 200 - len(ext)
	for end > 0 && !utf8.RuneStart(clean[end]) {
		end--
	}
	return clean[:end] + ext
}
func relativeWithin(path, base string) (string, bool) {
	rel, e := filepath.Rel(base, path)
	return rel, e == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel)
}
func noHiddenPath(rel string) bool {
	if rel == "." || rel == "" {
		return true
	}
	for _, p := range strings.Split(rel, string(os.PathSeparator)) {
		if strings.HasPrefix(p, ".") || p == "" {
			return false
		}
	}
	return true
}
func S3DestinationAllowed(canon, home string) bool {
	if rel, ok := relativeWithin(canon, home); ok {
		first := strings.Split(rel, string(os.PathSeparator))[0]
		return !strings.EqualFold(first, "Library") && noHiddenPath(rel)
	}
	if rel, ok := relativeWithin(canon, "/Volumes"); ok {
		return rel != "." && rel != "" && noHiddenPath(rel)
	}
	return false
}
func resolveS3Destination(raw, home string) (string, error) {
	dir := strings.TrimSpace(raw)
	if strings.HasPrefix(dir, "~") && dir != "~" && !strings.HasPrefix(dir, "~/") {
		return "", invalid(fmt.Sprintf("unsupported home path %q: use ~/… or an absolute path", dir))
	}
	if dir == "~" {
		dir = home
	} else if strings.HasPrefix(dir, "~/") {
		dir = filepath.Join(home, dir[2:])
	}
	info, e := os.Stat(dir)
	if !filepath.IsAbs(dir) || e != nil || !info.IsDir() {
		return "", invalid("destination is not an existing directory: " + dir)
	}
	canon, e := filepath.EvalSymlinks(dir)
	if e != nil {
		return "", invalid(fmt.Sprintf("destination %s: %v", dir, e))
	}
	home, e = filepath.EvalSymlinks(home)
	if e != nil || home == "" {
		return "", core.Error{Kind: core.Internal, Detail: "no home directory for the daemon user"}
	}
	if !S3DestinationAllowed(canon, home) {
		return "", core.Error{Kind: core.Forbidden, Detail: "downloads may only go to a folder in your home directory (not ~/Library or a hidden folder) or on an external volume: " + canon}
	}
	return canon, nil
}
func freeS3Path(dir, name string) (string, error) {
	first := filepath.Join(dir, name)
	if _, e := os.Stat(first); os.IsNotExist(e) {
		return first, nil
	}
	stem, ext := name, ""
	if n := strings.LastIndexByte(name, '.'); n > 0 {
		stem, ext = name[:n], name[n:]
	}
	for n := 1; n < 1000; n++ {
		p := filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, n, ext))
		if _, e := os.Stat(p); os.IsNotExist(e) {
			return p, nil
		}
	}
	return "", core.Error{Kind: core.Conflict, Detail: "too many copies of " + name + " in the destination"}
}

// Unlike the source's existence-check+rename fallback, this fallback never
// replaces a concurrent writer on filesystems that do not support hardlinks.
func placeS3NoOverwrite(part, dest, dir, name string) (string, error) {
	return placeS3NoOverwriteWithLink(part, dest, dir, name, os.Link)
}

func placeS3NoOverwriteWithLink(part, dest, dir, name string, link func(string, string) error) (string, error) {
	target := dest
	for range 1000 {
		e := link(part, target)
		if e == nil {
			return target, nil
		}
		if errors.Is(e, os.ErrExist) {
			target, e = freeS3Path(dir, name)
			if e != nil {
				return "", e
			}
			continue
		}
		file, e := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if errors.Is(e, os.ErrExist) {
			target, e = freeS3Path(dir, name)
			if e != nil {
				return "", e
			}
			continue
		}
		if e != nil {
			return "", fmt.Errorf("could not move the file into place: %w", e)
		}
		createdInfo, statErr := file.Stat()
		src, e := os.Open(part)
		if e == nil {
			_, e = io.CopyBuffer(file, src, make([]byte, 256*1024))
			_ = src.Close()
		}
		if e == nil {
			e = file.Sync()
		}
		closeErr := file.Close()
		if e == nil {
			e = closeErr
		}
		if e != nil {
			current, currentErr := os.Lstat(target)
			if statErr == nil && currentErr == nil && os.SameFile(createdInfo, current) {
				_ = syscall.Unlink(target)
			}
			return "", fmt.Errorf("could not move the file into place: %w", e)
		}
		return target, nil
	}
	return "", fmt.Errorf("too many copies of %s in the destination", name)
}

type tailBytes struct {
	buf []byte
	cap int
}

func (t *tailBytes) Write(p []byte) (int, error) {
	n := len(p)
	text := lossyUTF8(p)
	t.buf = append(t.buf, []byte(text)...)
	if len(t.buf) > t.cap {
		cut := len(t.buf) - t.cap
		for cut < len(t.buf) && !utf8.RuneStart(t.buf[cut]) {
			cut++
		}
		t.buf = t.buf[cut:]
	}
	return n, nil
}
func (s *Service) StartS3Download(ctx context.Context, a AccountRow, bucket string, req S3DownloadToRequest) (S3DownloadJob, error) {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return S3DownloadJob{}, invalid("AWS service is closed")
	}
	if e := ValidateS3Bucket(bucket); e != nil {
		return S3DownloadJob{}, e
	}
	if e := ValidateS3Key(req.Key); e != nil {
		return S3DownloadJob{}, e
	}
	dir, e := resolveS3Destination(req.LocalDir, s.home)
	if e != nil {
		return S3DownloadJob{}, e
	}
	head, e := s.HeadS3(ctx, a, bucket, req.Key, req.Region)
	if e != nil {
		return S3DownloadJob{}, e
	}
	name := S3LocalName(req.Key)
	dest, e := freeS3Path(dir, name)
	if e != nil {
		return S3DownloadJob{}, e
	}
	part := filepath.Join(dir, name+"."+core.NewID()+".otto-part")
	bin, e := s.binary()
	if e != nil {
		return S3DownloadJob{}, e
	}
	env, e := s.EnvFor(ctx, a, req.Region)
	if e != nil {
		return S3DownloadJob{}, e
	}
	jobCtx, cancel := context.WithCancel(s.lifecycle)
	cmd, e := s.childCommand(jobCtx, bin, []string{"s3", "cp", "s3://" + bucket + "/" + req.Key, "-", "--no-progress"}, env)
	if e != nil {
		cancel()
		return S3DownloadJob{}, e
	}
	stdout, e := cmd.StdoutPipe()
	if e != nil {
		cancel()
		return S3DownloadJob{}, internal(e)
	}
	tail := &tailBytes{cap: 4096}
	cmd.Stderr = tail
	if e = cmd.Start(); e != nil {
		cancel()
		stdout.Close()
		return S3DownloadJob{}, core.Error{Kind: core.Internal, Detail: "spawn aws s3 cp: " + e.Error()}
	}
	id := core.NewID()
	job := S3DownloadJob{ID: id, Bucket: bucket, Key: req.Key, LocalPath: dest, State: DownloadRunning, Total: head.Size}
	entry := &downloadEntry{account: a.ID, job: job, cancel: func() { cancel(); _ = stdout.Close() }, done: make(chan struct{}), part: part}
	s.mu.Lock()
	for k, v := range s.downloads {
		if !v.finished.IsZero() && time.Since(v.finished) >= KeepS3Finished {
			delete(s.downloads, k)
		}
	}
	if s.closed {
		s.mu.Unlock()
		entry.cancel()
		_ = cmd.Wait()
		return S3DownloadJob{}, invalid("AWS service is closed")
	}
	s.background.Add(1)
	s.downloads[id] = entry
	s.mu.Unlock()
	go func() {
		defer s.background.Done()
		var ownedPart os.FileInfo
		defer close(entry.done)
		defer cancel()
		outcome := func() error {
			file, e := os.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0666)
			if e != nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				return fmt.Errorf("could not create the file: %w", e)
			}
			defer file.Close()
			ownedPart, e = file.Stat()
			if e != nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				return fmt.Errorf("could not identify the file: %w", e)
			}
			buf := make([]byte, 256*1024)
			for {
				n, readErr := stdout.Read(buf)
				if n > 0 {
					written, e := file.Write(buf[:n])
					entry.bytes.Add(uint64(written))
					if e != nil || written != n {
						_ = cmd.Process.Kill()
						_ = stdout.Close()
						_ = cmd.Wait()
						if e == nil {
							e = io.ErrShortWrite
						}
						return fmt.Errorf("write failed: %w", e)
					}
				}
				if readErr != nil {
					if !errors.Is(readErr, io.EOF) {
						_ = cmd.Process.Kill()
						_ = cmd.Wait()
						return fmt.Errorf("read from aws: %w", readErr)
					}
					break
				}
			}
			if e = file.Sync(); e != nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				return fmt.Errorf("write failed: %w", e)
			}
			if e = cmd.Wait(); e != nil {
				first := ""
				for _, line := range strings.Split(string(tail.buf), "\n") {
					if line = strings.TrimSpace(line); line != "" {
						first = line
						break
					}
				}
				first = redact.RedactText(first).Value
				if first == "" {
					first = "aws s3 cp exited with " + cmd.ProcessState.String()
				}
				return errors.New(first)
			}
			return nil
		}()
		if outcome == nil {
			s.mu.Lock()
			cancelled := entry.cancelled || jobCtx.Err() != nil
			if !cancelled {
				entry.placing = true
			}
			s.mu.Unlock()
			if cancelled {
				outcome = context.Canceled
			} else {
				dest, outcome = placeS3NoOverwrite(part, dest, dir, name)
			}
		}
		unlinkOwnedS3Partial(part, ownedPart)
		s.mu.Lock()
		if !entry.cancelled {
			entry.job.Bytes = entry.bytes.Load()
			entry.finished = time.Now()
			if outcome == nil {
				entry.job.LocalPath = dest
				entry.job.State = DownloadCompleted
			} else {
				message := outcome.Error()
				entry.job.State = DownloadFailed
				entry.job.Error = &message
			}
		}
		s.mu.Unlock()
	}()
	s.Repo.TouchUsed(ctx, a.ID)
	return job, nil
}
func (s *Service) S3DownloadStatus(account, id string) (S3DownloadJob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.downloads[id]
	if !ok || e.account != account {
		return S3DownloadJob{}, core.Error{Kind: core.NotFound, Detail: "download job " + id}
	}
	job := e.job
	if job.State == DownloadRunning {
		job.Bytes = e.bytes.Load()
	}
	return job, nil
}
func (s *Service) CancelS3Download(account, id string) (S3DownloadJob, error) {
	s.mu.Lock()
	entry, ok := s.downloads[id]
	if !ok || entry.account != account {
		s.mu.Unlock()
		return S3DownloadJob{}, core.Error{Kind: core.NotFound, Detail: "download job " + id}
	}
	if entry.job.State != DownloadRunning {
		job := entry.job
		s.mu.Unlock()
		return job, nil
	}
	if entry.placing {
		done := entry.done
		s.mu.Unlock()
		<-done
		return s.S3DownloadStatus(account, id)
	}
	entry.cancelled = true
	entry.finished = time.Now()
	cancel, done := entry.cancel, entry.done
	s.mu.Unlock()
	cancel()
	<-done
	s.mu.Lock()
	if entry.job.State == DownloadRunning {
		entry.job.State = DownloadCancelled
	}
	job := entry.job
	s.mu.Unlock()
	return job, nil
}

// Only a successfully created partial may be removed; a collision or replacement belongs to someone else.
func unlinkOwnedS3Partial(path string, owned os.FileInfo) {
	if owned == nil {
		return
	}
	current, err := os.Lstat(path)
	if err == nil && os.SameFile(owned, current) {
		_ = syscall.Unlink(path)
	}
}
