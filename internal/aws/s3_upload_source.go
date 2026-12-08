package aws

import (
	"io"
	"sync"
)

// s3UploadSource closes the original blocking body on cancellation and joins
// every admitted Read before retirement. Read admission and close share a lock.
type s3UploadSource struct {
	source   io.ReadCloser
	mu       sync.Mutex
	closed   bool
	count    uint64
	readErr  error
	eof      bool
	reads    sync.WaitGroup
	once     sync.Once
	closeErr error
}

func (s *s3UploadSource) Read(p []byte) (int, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return 0, io.ErrClosedPipe
	}
	s.reads.Add(1)
	s.mu.Unlock()
	defer s.reads.Done()
	n, err := s.source.Read(p)
	s.mu.Lock()
	s.count += uint64(n)
	if err == io.EOF {
		s.eof = true
	} else if err != nil && s.readErr == nil {
		s.readErr = err
	}
	s.mu.Unlock()
	return n, err
}
func (s *s3UploadSource) state() (uint64, error, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.count, s.readErr, s.eof
}
func (s *s3UploadSource) Close() error {
	s.once.Do(func() { s.mu.Lock(); s.closed = true; s.mu.Unlock(); s.closeErr = s.source.Close(); s.reads.Wait() })
	return s.closeErr
}
