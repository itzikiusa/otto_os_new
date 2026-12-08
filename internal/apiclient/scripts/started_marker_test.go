package scripts

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// Pause after an actual partial write. Readers must not observe the final
// readiness pathname until the writer closes and commits the complete PID.
func TestStartedMarkerPublishesCompletePID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "started")
	partial := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	var once sync.Once
	var workers sync.WaitGroup
	workers.Add(1)
	t.Cleanup(func() { once.Do(func() { close(release) }); workers.Wait() })
	go func() {
		defer workers.Done()
		done <- publishStartedMarker(path, func(writer io.Writer) error {
			if _, err := io.WriteString(writer, "12"); err != nil {
				return err
			}
			close(partial)
			<-release
			_, err := io.WriteString(writer, "345")
			return err
		})
	}()
	select {
	case <-partial:
	case err := <-done:
		t.Fatalf("marker writer failed before paused partial write: %v", err)
	}
	if raw, err := os.ReadFile(path); !os.IsNotExist(err) {
		t.Errorf("incomplete PID marker became visible before publication: %q %v", raw, err)
	}
	once.Do(func() { close(release) })
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if pid := waitStarted(t, path); pid != 12345 {
		t.Fatalf("published readiness PID=%d, want12345", pid)
	}
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != "12345" {
		t.Fatalf("completed PID marker=%q %v", raw, err)
	}
}

func TestStartedMarkerWriteFailureDoesNotPublishReadiness(t *testing.T) {
	path := filepath.Join(t.TempDir(), "started")
	writeFailure := errors.New("private marker write failed")
	err := publishStartedMarker(path, func(writer io.Writer) error {
		_, err := io.WriteString(writer, "12")
		if err != nil {
			return err
		}
		return writeFailure
	})
	if !errors.Is(err, writeFailure) {
		t.Fatalf("writer error changed: %v", err)
	}
	if raw, err := os.ReadFile(path); !os.IsNotExist(err) {
		t.Fatalf("failed PID writer published readiness: %q %v", raw, err)
	}
}
