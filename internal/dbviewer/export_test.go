package dbviewer

import (
	"bytes"
	"context"
	"io"
	"otto/internal/core"
	"otto/internal/dbdrivers/exporter"
	"otto/internal/dbdrivers/model"
	"strings"
	"testing"
	"time"
)

func TestExportActualRedisWriterReadOnlyGuardAndSingleHistory(t *testing.T) {
	s, id, peer := queryFixture(t, false)
	ctx := context.Background()
	var out bytes.Buffer
	counts, _, e := s.ExportToWriter(ctx, id, "alice", "GET key", testPtr("kdb:003"), model.JSON, nil, exporter.NewDirectWriter(&out))
	mustOK(t, e)
	if counts.Rows != 1 || !strings.Contains(out.String(), "db3 fixture@example.com") {
		t.Fatal(counts, out.String())
	}
	history := mustValue(s.repository.ListHistory(ctx, id, 10))
	if len(history) != 1 || !history[0].OK || history[0].Statement != "GET key" {
		t.Fatal(history)
	}
	peer.mu.Lock()
	before := len(peer.commands)
	peer.mu.Unlock()
	_, _, e = s.ExportToWriter(ctx, id, "alice", "DEL key", nil, model.JSON, nil, exporter.NewDirectWriter(&out))
	if e == nil {
		t.Fatal("export reran a write")
	}
	peer.mu.Lock()
	after := len(peer.commands)
	peer.mu.Unlock()
	if before != after || len(mustValue(s.repository.ListHistory(ctx, id, 10))) != 1 {
		t.Fatal("refused export touched wire/history")
	}
}
func TestLocalExportRootGatePrecedesFileCreation(t *testing.T) {
	s, id, _ := queryFixture(t, false)
	path := t.TempDir() + "/must-not-exist/result.json"
	_, _, e := s.ExportToPath(context.Background(), id, "alice", "GET key", nil, model.JSON, nil, path)
	assertErrorKind(t, e, core.Forbidden, "root")
}

type monitoredExportBoundary struct {
	*resolutionDriver
	entered, stopped chan struct{}
}

func (d *monitoredExportBoundary) ExportToWriter(ctx context.Context, cfg model.Config, _ string, _ *string, _ model.ExportFormat, _ *uint64, _ model.ExportWriter) (model.ExportCounts, error) {
	if string(cfg.Params["__read_only_execution"]) != "true" {
		panic("missing native readonly")
	}
	close(d.entered)
	<-ctx.Done()
	close(d.stopped)
	return model.ExportCounts{}, ctx.Err()
}
func TestExportRevocationCancelsNativeStreamAndRecordsFailure(t *testing.T) {
	s, _, c, base := resolutionFixture(t)
	driver := &monitoredExportBoundary{resolutionDriver: base, entered: make(chan struct{}), stopped: make(chan struct{})}
	s.registry.drivers[model.Redis] = driver
	s.eligibilityTick = 5 * time.Millisecond
	_ = storePolicy(t, s.pool, policyFor(c.ID, "alice", []string{"discover", "db_browse", "db_query", "db_data", "db_export"}, nil))
	done := make(chan error, 1)
	go func() {
		_, _, e := s.ExportToWriter(context.Background(), c.ID, "alice", "GET key", nil, model.JSON, nil, exporter.NewDirectWriter(io.Discard))
		done <- e
	}()
	select {
	case <-driver.entered:
	case <-time.After(time.Second):
		t.Fatal("native stream never started")
	}
	_ = storePolicy(t, s.pool, policyFor(c.ID, "bob", []string{"discover"}, nil))
	select {
	case e := <-done:
		if e == nil {
			t.Fatal("revoked export succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("revocation not observed")
	}
	select {
	case <-driver.stopped:
	case <-time.After(time.Second):
		t.Fatal("native stream not canceled")
	}
	history := mustValue(s.repository.ListHistory(context.Background(), c.ID, 10))
	if len(history) != 1 || history[0].OK || history[0].Error == nil {
		t.Fatal(history)
	}
}
