package usage

import (
	"context"
	"io"
	"net/http"
	"os"
	"otto/internal/usage/reportmodel"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSourceStatusCountsDiskCacheAndTailerOwnership(t *testing.T) {
	var parts atomic.Int32
	ch, _ := openFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		switch {
		case strings.Contains(string(b), "version()"):
			io.WriteString(w, `{"v":"fixture"}`+"\n")
		case strings.Contains(string(b), "sum(bytes_on_disk)"):
			parts.Add(1)
			io.WriteString(w, `{"n":"123"}`+"\n")
		default:
			io.WriteString(w, `{"u":18446744073709551615,"m":"2"}`+"\n")
		}
	}))
	e := &Engine{ch: ch, bin: "owned-private-binary", dir: t.TempDir(), config: DefaultConfig()}
	cause := "retry"
	e.SetTailerStatus(reportmodel.TailerStatus{State: reportmodel.Retrying, Cause: &cause})
	cause = "mutated"
	e.StoreMetric(context.Background(), Metric{})
	s := e.Status(context.Background())
	if !s.Available || s.UsageRows != ^uint64(0) || s.MetricRows != 3 || s.DiskBytes != 123 || s.Tailer == nil || *s.Tailer.Cause != "retry" || s.Version == nil || *s.Version != "ClickHouse server version fixture" {
		t.Fatal(s)
	}
	*s.Tailer.Cause = "mutated copy"
	s = e.Status(context.Background())
	if parts.Load() != 1 || *s.Tailer.Cause != "retry" {
		t.Fatal(s, parts.Load())
	}
}
func TestSourceDiskFallbackCountsSymlinkWithoutFollowingIt(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "unowned"), make([]byte, 1000), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "owned"), make([]byte, 7), 0600); err != nil {
		t.Fatal(err)
	}
	if n := dirSize(dir); n != uint64(len(outside)+7) {
		t.Fatal(n)
	}
}
