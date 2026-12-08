//go:build reportdelivery_permissions && unix

package reportdelivery

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// Run this single test in its own process: umask is process global. Source
// tokio::fs::write uses ordinary 0666 creation, including group write when the
// caller's umask permits it. This is not Vault's durable/private writer.
func TestSourceReportCreationHonorsGroupWritableUmask(t *testing.T) {
	service, _, _, _ := fixture(t, nil)
	previous := syscall.Umask(0002)
	defer syscall.Umask(previous)
	path := filepath.Join(t.TempDir(), "report.md")
	must(t, service.WriteReport(context.Background(), path, "private report"))
	info, e := os.Stat(path)
	must(t, e)
	if info.Mode().Perm() != 0664 {
		t.Fatalf("source ordinary report mode: got %04o want 0664", info.Mode().Perm())
	}
}
