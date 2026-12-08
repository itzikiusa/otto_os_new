package usage

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

type metadataOnlyReclaimer struct {
	command                     string
	inspections, signals, waits int
}

func (r *metadataOnlyReclaimer) Command(context.Context, uint32) (string, error) {
	r.inspections++
	return r.command, nil
}
func (r *metadataOnlyReclaimer) Signal(uint32, syscall.Signal) error        { r.signals++; return nil }
func (r *metadataOnlyReclaimer) Alive(uint32) bool                          { return true }
func (r *metadataOnlyReclaimer) Sleep(context.Context, time.Duration) error { r.waits++; return nil }

// A copied status is historical metadata, never an original native owner lease.
// This fixture has no actual processes and cannot signal the host.
func TestCopiedClickHouseStatusNeverReconstructsSignalAuthority(t *testing.T) {
	for _, suffix := range []string{"", "-other-live-profile"} {
		t.Run(suffix, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "status"), []byte("PID: 42\n"), 0600); err != nil {
				t.Fatal(err)
			}
			r := &metadataOnlyReclaimer{command: "clickhouse server --config-file=" + dir + suffix + "/server/config.xml"}
			ReclaimDir(context.Background(), dir, r)
			if r.inspections != 0 || r.signals != 0 || r.waits != 0 {
				t.Fatalf("copied status reconstructed process authority: inspections=%d signals=%d waits=%d; no owner handle exists", r.inspections, r.signals, r.waits)
			}
			b, err := os.ReadFile(filepath.Join(dir, "status"))
			if err != nil || string(b) != "PID: 42\n" {
				t.Fatalf("historical status changed: %q %v", b, err)
			}
		})
	}
}
