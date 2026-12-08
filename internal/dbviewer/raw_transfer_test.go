//go:build !connectors_redis_only

package dbviewer

import (
	"bytes"
	"context"
	"errors"
	"github.com/ClickHouse/ch-go/proto"
	"io"
	"otto/internal/core"
	"otto/internal/dbdrivers/clickhouse"
	"otto/internal/dbdrivers/model"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type ownedRawBody struct {
	io.Reader
	closed atomic.Int32
}

func (b *ownedRawBody) Close() error { b.closed.Add(1); return nil }

type rawTransferBoundary struct {
	afterImport  func() error
	consumeBlock func(clickhouse.NativeBlock) error
	nativeBlock  clickhouse.NativeBlock
	*resolutionDriver
	clickhouse.TransferDriver
	importCalls, exportCalls int
	body                     []byte
	queryID                  string
	readonly                 bool
}

func (d *rawTransferBoundary) RawImport(_ context.Context, _ model.Config, request clickhouse.RawImportRequest, body io.ReadCloser) (clickhouse.RawResult, error) {
	d.importCalls++
	d.queryID = request.Options.QueryID
	var e error
	d.body, e = io.ReadAll(body)
	if d.afterImport != nil {
		if err := d.afterImport(); err != nil {
			return clickhouse.RawResult{}, err
		}
	}
	return clickhouse.RawResult{QueryID: d.queryID, Completion: "framed-final-progress"}, e
}
func (d *rawTransferBoundary) RawExport(_ context.Context, cfg model.Config, request clickhouse.RawExportRequest, writer io.Writer) (clickhouse.RawResult, error) {
	d.exportCalls++
	d.queryID = request.Options.QueryID
	d.readonly = string(cfg.Params["__read_only_execution"]) == "true"
	_, e := writer.Write([]byte{0, 255, 10})
	return clickhouse.RawResult{QueryID: d.queryID, Completion: "framed-final-progress"}, e
}
func (d *rawTransferBoundary) Cancel(context.Context, model.Config, model.QueryHandle) error {
	return nil
}
func rawTransferFixture(t *testing.T) (*Service, string, *rawTransferBoundary) {
	t.Helper()
	s, _, c, base := resolutionFixture(t)
	base.engine = model.Clickhouse
	_, e := s.pool.Writer.Exec(`UPDATE connections SET kind='clickhouse' WHERE id=?`, c.ID)
	mustOK(t, e)
	driver := &rawTransferBoundary{resolutionDriver: base}
	s.registry.drivers[model.Clickhouse] = driver
	return s, c.ID, driver
}
func TestRawImportBodyOwnershipIdentityAndNoCellConversion(t *testing.T) {
	s, id, driver := rawTransferFixture(t)
	payload := []byte{0, 255, 1, '\n', '"'}
	body := &ownedRawBody{Reader: bytes.NewReader(payload)}
	result := mustValue(s.RawImport(context.Background(), id, "root", clickhouse.RawImportRequest{Database: "app", Table: "events", Options: clickhouse.RawOptions{Format: "Parquet", QueryID: "caller-id"}}, body, false))
	if !bytes.Equal(driver.body, payload) || body.closed.Load() == 0 || result.QueryID == "caller-id" || result.QueryID == "" {
		t.Fatal("raw payload/ownership/ID changed", body.closed.Load())
	}
	if len(mustValue(s.repository.ListHistory(context.Background(), id, 10))) != 0 {
		t.Fatal("raw payload entered generic SQL history")
	}
	denied := &ownedRawBody{Reader: strings.NewReader("not read")}
	_, e := s.RawImport(context.Background(), "missing", "root", clickhouse.RawImportRequest{Database: "app", Table: "events"}, denied, false)
	assertErrorKind(t, e, core.NotFound, "")
	if denied.closed.Load() == 0 {
		t.Fatal("rejected body not closed")
	}
}
func TestRawExportUsesExistingReadGateAndNativeReadOnly(t *testing.T) {
	s, id, driver := rawTransferFixture(t)
	var out bytes.Buffer
	result := mustValue(s.RawExport(context.Background(), id, "root", clickhouse.RawExportRequest{Database: "app", Statement: "SELECT 1", Options: clickhouse.RawOptions{Format: "Parquet", QueryID: "caller-id"}}, &out))
	if !driver.readonly || !bytes.Equal(out.Bytes(), []byte{0, 255, 10}) || result.QueryID == "caller-id" {
		t.Fatal(driver.readonly, out.Bytes(), result)
	}
	_, e := s.RawExport(context.Background(), id, "root", clickhouse.RawExportRequest{Database: "app", Statement: "INSERT INTO events VALUES (1)"}, &out)
	assertErrorKind(t, e, core.Forbidden, "export re-runs")
	if driver.exportCalls != 1 {
		t.Fatal("write reached export transport")
	}
}
func TestRawTransferMissingNativeExtensionFails(t *testing.T) {
	s, _, c, _ := resolutionFixture(t)
	_, e := s.RawCapabilities(context.Background(), c.ID, "root", nil)
	assertErrorKind(t, e, core.Invalid, "ClickHouse")
}

func TestRawTransferFinalGateRejectsLegacyEndpointGenerationChange(t *testing.T) {
	s, id, driver := rawTransferFixture(t)
	driver.afterImport = func() error {
		_, e := s.pool.Writer.Exec(`UPDATE connections SET params_json=json_set(params_json,'$.host','changed.invalid') WHERE id=?`, id)
		return e
	}
	body := &ownedRawBody{Reader: strings.NewReader("synthetic")}
	_, e := s.RawImport(context.Background(), id, "root", clickhouse.RawImportRequest{Database: "app", Table: "events"}, body, false)
	assertErrorKind(t, e, core.Forbidden, "credentials changed")
}

func TestRawTransferFinalGateRejectsSameLengthSecretRotation(t *testing.T) {
	s, id, driver := rawTransferFixture(t)
	driver.afterImport = func() error { s.secrets.store.(*secretFixture).value = "fixture-passwore"; return nil }
	body := &ownedRawBody{Reader: strings.NewReader("synthetic")}
	_, e := s.RawImport(context.Background(), id, "root", clickhouse.RawImportRequest{Database: "app", Table: "events"}, body, false)
	assertErrorKind(t, e, core.Forbidden, "credentials changed")
}
func (d *rawTransferBoundary) NativeImportBlocks(ctx context.Context, _ model.Config, request clickhouse.NativeImportRequest, producer clickhouse.NativeProducer) (clickhouse.RawResult, error) {
	d.queryID = request.QueryID
	block, e := producer(ctx)
	if e != nil {
		return clickhouse.RawResult{}, e
	}
	if d.consumeBlock != nil {
		if e = d.consumeBlock(block); e != nil {
			return clickhouse.RawResult{}, e
		}
	}
	return clickhouse.RawResult{QueryID: request.QueryID, Completion: "native-end-of-stream"}, nil
}
func (d *rawTransferBoundary) NativeExportBlocks(ctx context.Context, cfg model.Config, request clickhouse.NativeExportRequest, consumer clickhouse.NativeConsumer) (clickhouse.RawResult, error) {
	d.queryID = request.QueryID
	d.readonly = string(cfg.Params["__read_only_execution"]) == "true"
	e := consumer(ctx, d.nativeBlock)
	return clickhouse.RawResult{QueryID: request.QueryID, Completion: "native-end-of-stream"}, e
}
func TestNativeTransferPassesTypedColumnBuffersWithoutCells(t *testing.T) {
	s, id, driver := rawTransferFixture(t)
	column := new(proto.ColUInt64)
	column.Append(7)
	column.Append(9007199254740993)
	block := clickhouse.NativeBlock{Columns: proto.Input{{Name: "id", Data: column}}, Rows: 2}
	driver.consumeBlock = func(got clickhouse.NativeBlock) error {
		if got.Rows != 2 || len(got.Columns) != 1 || got.Columns[0].Data != column {
			return errors.New("native producer buffer copied/converted")
		}
		return nil
	}
	result := mustValue(s.NativeImportBlocks(context.Background(), id, "root", clickhouse.NativeImportRequest{Database: "app", Table: "events", QueryID: "caller-id"}, func(context.Context) (clickhouse.NativeBlock, error) { return block, nil }, false))
	if result.QueryID == "caller-id" || result.Completion != "native-end-of-stream" {
		t.Fatal(result)
	}
	driver.nativeBlock = block
	calls := 0
	_ = mustValue(s.NativeExportBlocks(context.Background(), id, "root", clickhouse.NativeExportRequest{Database: "app", Statement: "SELECT id FROM events"}, func(_ context.Context, got clickhouse.NativeBlock) error {
		calls++
		if got.Columns[0].Data != column {
			return errors.New("native consumer buffer converted")
		}
		return nil
	}))
	if !driver.readonly || calls != 1 {
		t.Fatal("native export authority/callback", driver.readonly, calls)
	}
}

type blockingRawBoundary struct {
	*rawTransferBoundary
	entered, stopped chan struct{}
	cancels          atomic.Int32
}

func (d *blockingRawBoundary) RawExport(ctx context.Context, _ model.Config, request clickhouse.RawExportRequest, _ io.Writer) (clickhouse.RawResult, error) {
	d.queryID = request.Options.QueryID
	close(d.entered)
	<-ctx.Done()
	close(d.stopped)
	return clickhouse.RawResult{}, ctx.Err()
}
func (d *blockingRawBoundary) Cancel(_ context.Context, _ model.Config, handle model.QueryHandle) error {
	if handle.Kind != model.ClickhouseQueryID || handle.Text != d.queryID {
		panic("wrong native transfer cancellation target")
	}
	d.cancels.Add(1)
	return nil
}
func TestRawTransferReloadsDisabledActorAndCancelsOwnedContextOnly(t *testing.T) {
	s, id, base := rawTransferFixture(t)
	driver := &blockingRawBoundary{rawTransferBoundary: base, entered: make(chan struct{}), stopped: make(chan struct{})}
	s.registry.drivers[model.Clickhouse] = driver
	s.eligibilityTick = 5 * time.Millisecond
	done := make(chan error, 1)
	go func() {
		_, e := s.RawExport(context.Background(), id, "root", clickhouse.RawExportRequest{Database: "app", Statement: "SELECT 1"}, io.Discard)
		done <- e
	}()
	select {
	case <-driver.entered:
	case <-time.After(time.Second):
		t.Fatal("raw export not started")
	}
	_, e := s.pool.Writer.Exec(`UPDATE users SET disabled=1 WHERE id='root'`)
	mustOK(t, e)
	select {
	case e := <-done:
		assertErrorKind(t, e, core.Forbidden, "account disabled")
	case <-time.After(time.Second):
		t.Fatal("actor revocation not observed")
	}
	select {
	case <-driver.stopped:
	case <-time.After(time.Second):
		t.Fatal("raw native operation not canceled")
	}
	if driver.cancels.Load() != 0 {
		t.Fatal("transfer UUID incorrectly sent to legacy SQL-comment cancel", driver.cancels.Load())
	}
}
