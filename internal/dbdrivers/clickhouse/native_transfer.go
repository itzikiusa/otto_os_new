package clickhouse

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	ch "github.com/ClickHouse/ch-go"
	"github.com/ClickHouse/ch-go/proto"
	"github.com/google/uuid"
	"io"
	"otto/internal/dbdrivers/model"
	"sort"
	"strings"
	"time"
)

func nativeTransferSettings(settings map[string]string) []ch.Setting {
	keys := make([]string, 0, len(settings))
	for k := range settings {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]ch.Setting, 0, len(keys))
	for _, k := range keys {
		out = append(out, ch.Setting{Key: k, Value: settings[k], Important: true})
	}
	return out
}
func transferScopedConfig(cfg model.Config, database string) model.Config {
	if database != "" {
		cfg.Database = &database
	}
	return cfg
}
func transferQueryID(id string) string {
	if id != "" {
		return id
	}
	return uuid.NewString()
}

// Auxiliary packets are decoded and discarded without row/cell conversion. A
// fresh schema per packet permits different totals/extremes layouts.
type nativeTransferDiscard struct{ fileLimits *NativeFileLimits }

func (d nativeTransferDiscard) DecodeResult(r *proto.Reader, v int, b proto.Block) error {
	return (&nativeBulkResult{fileLimits: d.fileLimits}).DecodeResult(r, v, b)
}
func (d *Driver) NativeExportBlocks(caller context.Context, cfg model.Config, request NativeExportRequest, consumer NativeConsumer) (RawResult, error) {
	return d.nativeExportBlocks(caller, cfg, request, consumer, nil)
}

// File adapter budgets are scoped to its result decoding, never to ordinary
// typed-block exports or the driver's cached/query transports.
func (d *Driver) nativeExportBlocks(caller context.Context, cfg model.Config, request NativeExportRequest, consumer NativeConsumer, limits *NativeFileLimits) (RawResult, error) {
	id := transferQueryID(request.QueryID)
	out := RawResult{QueryID: id}
	if consumer == nil {
		return out, fmt.Errorf("clickhouse: native consumer is required")
	}
	if transportFor(cfg) != transportNative {
		return out, fmt.Errorf("clickhouse: typed blocks require configured native transport")
	}
	if e := validateTransferSettings(request.Settings); e != nil {
		return out, e
	}
	if e := cfg.Check(); e != nil {
		return out, e
	}
	ctx, cancel := cfg.Context(caller)
	defer cancel()
	if e := ctx.Err(); e != nil {
		return out, e
	}
	sql, e := prepareTransferSelect(ctx, d.connections.parser, request.Statement)
	if e != nil {
		return out, e
	}
	client, e := nativeConnect(ctx, transferScopedConfig(cfg, request.Database))
	if e != nil {
		return out, upstream(e)
	}
	defer client.Close()
	stopClose := nativeTransferCloseOnCancel(ctx, client)
	defer stopClose()
	defer func() {
		if ctx.Err() != nil {
			nativeTransferKillExact(cfg, id)
		}
	}()
	decoder := &nativeBulkResult{fileLimits: limits}
	var sinkErr error
	rows := uint64(0)
	e = client.Do(ctx, ch.Query{Body: sql, QueryID: id, Settings: nativeTransferSettings(request.Settings), Result: decoder, AuxiliaryResult: nativeTransferDiscard{fileLimits: limits}, OnResult: func(run context.Context, b proto.Block) error {
		if b.Rows < 0 {
			return fmt.Errorf("clickhouse: invalid bulk row count")
		}
		if uint64(b.Rows) > ^uint64(0)-rows {
			return fmt.Errorf("clickhouse: native row count overflow")
		}
		if e := consumer(run, decoder.Block()); e != nil {
			sinkErr = e
			client.Close()
			return e
		}
		rows += uint64(b.Rows)
		return nil
	}})
	if e != nil {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		if sinkErr != nil {
			e = sinkErr
		}
		return out, upstream(e)
	}
	if client.IsClosed() {
		return out, fmt.Errorf("clickhouse: native transfer closed before completion")
	}
	out.Rows = &rows
	out.Completion = "native-end-of-stream"
	return out, nil
}

// nativeInputSlot keeps ch-go's fixed Input slice stable while the producer
// supplies a different typed buffer per block. No scalar values are inspected.
type nativeInputSlot struct {
	declared proto.ColumnType
	current  proto.ColInput
	empty    bool
}

func (s *nativeInputSlot) Type() proto.ColumnType { return s.declared }
func (s *nativeInputSlot) Rows() int {
	if s.empty {
		return 0
	}
	return s.current.Rows()
}
func (s *nativeInputSlot) EncodeState(b *proto.Buffer) {
	if v, ok := s.current.(proto.StateEncoder); ok {
		v.EncodeState(b)
	}
}
func (s *nativeInputSlot) EncodeColumn(b *proto.Buffer) { s.current.EncodeColumn(b) }
func (s *nativeInputSlot) WriteColumn(w *proto.Writer)  { s.current.WriteColumn(w) }
func (s *nativeInputSlot) Prepare() error {
	if v, ok := s.current.(proto.Preparable); ok {
		return v.Prepare()
	}
	return nil
}
func (s *nativeInputSlot) Infer(t proto.ColumnType) error {
	if !bulkSchemaTypeEqual(s.declared, t) {
		return fmt.Errorf("clickhouse: native import server type %q differs from producer type %q", t, s.declared)
	}
	return nil
}
func canonicalBulkDecimal(t proto.ColumnType) proto.ColumnType {
	kind, args, e := typeParts(string(t))
	if e != nil {
		return t
	}
	p := map[string]int{"Decimal32": 9, "Decimal64": 18, "Decimal128": 38, "Decimal256": 76}[kind]
	if p != 0 && len(args) == 1 {
		return proto.ColumnType(fmt.Sprintf("Decimal(%d,%s)", p, args[0]))
	}
	return t
}
func bulkSchemaTypeEqual(a, b proto.ColumnType) bool {
	a, b = canonicalBulkDecimal(a), canonicalBulkDecimal(b)
	if a == b {
		return true
	}
	ak, aa, e := typeParts(string(a))
	if e != nil {
		return false
	}
	bk, ba, e := typeParts(string(b))
	if e != nil {
		return false
	}
	if ak != bk || len(aa) != len(ba) {
		return false
	}
	for i := range aa {
		left, right := aa[i], ba[i]
		if ak == "Tuple" || ak == "Nested" {
			left, right = tupleType(left), tupleType(right)
			// Field identities and order remain significant; only their physical
			// types may use equivalent Decimal aliases.
			if strings.TrimSpace(strings.TrimSuffix(aa[i], left)) != strings.TrimSpace(strings.TrimSuffix(ba[i], right)) {
				return false
			}
		}
		if !bulkSchemaTypeEqual(proto.ColumnType(left), proto.ColumnType(right)) {
			return false
		}
	}
	return true
}
func validateNativeBlock(b NativeBlock) error {
	if b.Rows < 0 || len(b.Columns) == 0 {
		return fmt.Errorf("clickhouse: native block requires schema and nonnegative rows")
	}
	names := map[string]bool{}
	for _, v := range b.Columns {
		if v.Data == nil || v.Name == "" || names[v.Name] {
			return fmt.Errorf("clickhouse: native block column schema is invalid")
		}
		names[v.Name] = true
		if v.Data.Rows() != b.Rows {
			return fmt.Errorf("clickhouse: native block row count does not match column %q", v.Name)
		}
	}
	return nil
}
func (d *Driver) NativeImportBlocks(caller context.Context, cfg model.Config, request NativeImportRequest, producer NativeProducer) (RawResult, error) {
	id := transferQueryID(request.QueryID)
	out := RawResult{QueryID: id}
	if producer == nil {
		return out, fmt.Errorf("clickhouse: native producer is required")
	}
	if transportFor(cfg) != transportNative {
		return out, fmt.Errorf("clickhouse: typed blocks require configured native transport")
	}
	if e := validateTransferSettings(request.Settings); e != nil {
		return out, e
	}
	if request.Table == "" {
		return out, fmt.Errorf("clickhouse: native import table is required")
	}
	if e := cfg.Check(); e != nil {
		return out, e
	}
	ctx, cancel := cfg.Context(caller)
	defer cancel()
	if e := ctx.Err(); e != nil {
		return out, e
	}
	first, e := producer(ctx)
	producerEnded := errors.Is(e, io.EOF)
	if e != nil && !producerEnded {
		return out, fmt.Errorf("clickhouse: native import requires an initial typed schema block: %w", e)
	}
	if e = validateNativeBlock(first); e != nil {
		return out, e
	}
	if len(request.Columns) > 0 {
		if len(request.Columns) != len(first.Columns) {
			return out, fmt.Errorf("clickhouse: native import column list differs from block schema")
		}
		for i, n := range request.Columns {
			if first.Columns[i].Name != n {
				return out, fmt.Errorf("clickhouse: native import column order differs from block schema")
			}
		}
	}
	slots := make([]*nativeInputSlot, len(first.Columns))
	input := make(proto.Input, len(slots))
	names := make([]string, len(slots))
	for i, v := range first.Columns {
		slots[i] = &nativeInputSlot{declared: v.Data.Type(), current: v.Data}
		input[i] = proto.InputColumn{Name: v.Name, Data: slots[i]}
		names[i] = "`" + escapeIdentifier(v.Name) + "`"
	}
	table := "`" + escapeIdentifier(request.Table) + "`"
	if request.Database != "" {
		table = "`" + escapeIdentifier(request.Database) + "`." + table
	}
	sql := "INSERT INTO " + table + " (" + strings.Join(names, ",") + ") VALUES"
	client, e := nativeConnect(ctx, transferScopedConfig(cfg, request.Database))
	if e != nil {
		return out, upstream(e)
	}
	defer client.Close()
	stopClose := nativeTransferCloseOnCancel(ctx, client)
	defer stopClose()
	defer func() {
		if ctx.Err() != nil {
			nativeTransferKillExact(cfg, id)
		}
	}()
	rows := uint64(first.Rows)
	var sourceErr error
	load := func(run context.Context) (retErr error) {
		defer func() {
			if retErr != nil && !errors.Is(retErr, io.EOF) {
				sourceErr = retErr
				client.Close()
			}
		}()
		if producerEnded {
			for _, slot := range slots {
				slot.empty = true
			}
			return io.EOF
		}
		next, e := producer(run)
		tail := errors.Is(e, io.EOF)
		if tail {
			producerEnded = true
			if len(next.Columns) == 0 && next.Rows == 0 {
				for _, slot := range slots {
					slot.empty = true
				}
				return io.EOF
			}
		}
		if e != nil && !tail {
			return e
		}
		if e = validateNativeBlock(next); e != nil {
			return e
		}
		if len(next.Columns) != len(input) {
			return fmt.Errorf("clickhouse: native import schema column count changed")
		}
		for i, v := range next.Columns {
			if v.Name != input[i].Name || !bulkSchemaTypeEqual(v.Data.Type(), slots[i].declared) {
				return fmt.Errorf("clickhouse: native import schema changed")
			}
		}
		if uint64(next.Rows) > ^uint64(0)-rows {
			return fmt.Errorf("clickhouse: native import row count overflow")
		}
		for i, v := range next.Columns {
			slots[i].current = v.Data
			slots[i].empty = false
		}
		rows += uint64(next.Rows)
		if tail {
			return io.EOF
		}
		return nil
	}
	e = client.Do(ctx, ch.Query{Body: sql, QueryID: id, Settings: nativeTransferSettings(request.Settings), Input: input, OnInput: load, AuxiliaryResult: nativeTransferDiscard{}})
	if e != nil {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		if sourceErr != nil {
			e = sourceErr
		}
		return out, upstream(e)
	}
	if client.IsClosed() {
		return out, fmt.Errorf("clickhouse: native transfer closed before completion")
	}
	out.Rows = &rows
	out.Completion = "native-end-of-stream"
	return out, nil
}

// The native protocol query ID is opaque data. It never becomes SQL-comment
// identity. A cancellation control connection may clear only Otto's local
// read-only execution wrapper, and still uses the original user's server grants.
// KILL is exact-ID and same-user, bounded and joined before returning.
func nativeTransferKillExact(cfg model.Config, id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	control := cfg
	control.Lifecycle = nil
	control.Params = make(map[string]json.RawMessage, len(cfg.Params))
	for k, v := range cfg.Params {
		if k != "__read_only_execution" {
			control.Params[k] = v
		}
	}
	client, e := nativeConnect(ctx, control)
	if e != nil {
		return
	}
	defer client.Close()
	_ = client.Do(ctx, ch.Query{Body: "KILL QUERY WHERE query_id = '" + escape(id) + "' AND user = currentUser() ASYNC", AuxiliaryResult: nativeTransferDiscard{}})
}

func nativeTransferCloseOnCancel(ctx context.Context, client *ch.Client) func() {
	joined := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { client.Close(); close(joined) })
	return func() {
		if !stop() {
			<-joined
		}
	}
}
