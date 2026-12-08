package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/sqlutil"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A lease owns precisely this native session. Retiring it removes its pool
// ownership before closing, so unread user results never get drained by reuse.
type lease struct {
	pooled              *pgxpool.Conn
	pool                *poolRef
	conn                *pgx.Conn
	names               map[uint32]string
	decodeTypes         map[uint32]uint32
	cancelToken         *model.CancelToken
	retired, background bool
}

func (d *Driver) lease(ctx context.Context, cfg model.Config) (*lease, error) {
	p, e := d.pool(ctx, cfg)
	if e != nil {
		return nil, e
	}
	c, e := acquire(ctx, p)
	if e != nil {
		p.release()
		return nil, e
	}
	return &lease{pooled: c, pool: p, conn: c.Conn(), names: map[uint32]string{}, decodeTypes: map[uint32]uint32{}}, nil
}
func (l *lease) retire() {
	if !l.retired {
		l.cancelToken.RetireHandle()
		l.retired = true
		c := l.pooled.Hijack()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = c.Close(ctx)
	}
}
func (l *lease) release() {
	if l.background {
		return
	}
	if !l.retired {
		l.pooled.Release()
	}
	l.pool.release()
}
func (l *lease) simple(ctx context.Context, sql string) ([]*pgconn.Result, error) {
	r, e := l.conn.PgConn().Exec(ctx, sql).ReadAll()
	return r, upstream(e)
}
func (l *lease) setup(ctx context.Context, statement string, token *model.CancelToken) error {
	results, e := l.simple(ctx, statement)
	if e != nil {
		return e
	}
	for _, r := range results {
		for _, row := range r.Rows {
			if len(row) > 0 {
				if pid, e := strconv.ParseInt(string(row[0]), 10, 32); e == nil && token != nil {
					token.Set(model.QueryHandle{Kind: model.PostgresBackendPID, PID: int32(pid)})
				}
			}
		}
	}
	return nil
}
func (l *lease) rollback() {
	if !l.retired {
		ctx, cancel := context.WithTimeout(context.Background(), acquireTimeout)
		defer cancel()
		if _, e := l.simple(ctx, "ROLLBACK"); e != nil {
			l.retire()
		}
	}
}
func (l *lease) resetTimeout() {
	if l.retired {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), acquireTimeout)
	defer cancel()
	if _, e := l.simple(ctx, "RESET statement_timeout"); e != nil {
		l.retire()
	}
}
func (l *lease) resetInBackground() {
	if l.retired {
		return
	}
	l.background = true
	go func() {
		defer l.pool.release()
		l.resetTimeout()
		if !l.retired {
			l.pooled.Release()
		}
	}()
}
func returnsRows(sql string) bool {
	return sqlutil.ReadClassOf(sqlutil.Postgres, sql, nil).ReturnsRows()
}
func plusOne(n uint64) uint64 {
	if n == math.MaxUint64 {
		return n
	}
	return n + 1
}
func typeName(types *pgtype.Map, oid uint32) string {
	if oid == 790 {
		return "MONEY"
	}
	if t, ok := types.TypeForOID(oid); ok {
		if t.Name == "char" {
			return `"CHAR"`
		}
		if t.Name == "_char" {
			return `"CHAR"[]`
		}
		if strings.HasPrefix(t.Name, "_") {
			return strings.ToUpper(strings.TrimPrefix(t.Name, "_")) + "[]"
		}
		return strings.ToUpper(t.Name)
	}
	return ""
}

// SQLx resolves custom OIDs while describing the statement. pgconn exposes raw
// OIDs instead. Resolve only missing names on an independent native connection:
// the result stream already occupies this connection, and the main pool may be
// fully leased by other streams. This never queries arbitrary user SQL twice.
func (l *lease) columns(ctx context.Context, fields []pgconn.FieldDescription) ([]model.Column, error) {
	var missing []uint32
	seen := map[uint32]bool{}
	for _, f := range fields {
		if typeName(l.conn.TypeMap(), f.DataTypeOID) == "" && l.names[f.DataTypeOID] == "" && !seen[f.DataTypeOID] {
			missing = append(missing, f.DataTypeOID)
			seen[f.DataTypeOID] = true
		}
	}
	if len(missing) > 0 {
		controlCtx, cancel := context.WithTimeout(ctx, acquireTimeout)
		defer cancel()
		control, e := pgx.ConnectConfig(controlCtx, l.pool.pool.Config().ConnConfig.Copy())
		if e != nil {
			return nil, upstream(e)
		}
		defer func() {
			closeCtx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			_ = control.Close(closeCtx)
		}()
		rows, e := control.Query(controlCtx, `WITH RECURSIVE referenced_types AS (
 SELECT oid,typname,typtype::text,typbasetype,typelem FROM pg_catalog.pg_type WHERE oid = ANY($1::oid[])
 UNION
 SELECT p.oid,p.typname,p.typtype::text,p.typbasetype,p.typelem FROM pg_catalog.pg_type p
 JOIN referenced_types t ON p.oid=t.typbasetype OR p.oid=t.typelem
) SELECT oid,typname,typtype,typbasetype,typelem FROM referenced_types`, missing)
		if e != nil {
			return nil, upstream(e)
		}
		type declaration struct {
			name, kind    string
			base, element uint32
		}
		decls := map[uint32]declaration{}
		for rows.Next() {
			var oid uint32
			var decl declaration
			if e := rows.Scan(&oid, &decl.name, &decl.kind, &decl.base, &decl.element); e != nil {
				rows.Close()
				return nil, upstream(e)
			}
			l.names[oid] = decl.name
			decls[oid] = decl
		}
		if e := rows.Err(); e != nil {
			return nil, upstream(e)
		}
		// sqlx's checked scalar equality accepts a domain's base OID, and
		// Vec<T> accepts array elements compatible with T (including domains).
		// Other derived types retain the exact raw cascade fallback.
		var baseOID func(uint32, map[uint32]bool) uint32
		baseOID = func(oid uint32, visiting map[uint32]bool) uint32 {
			if visiting[oid] {
				return 0
			}
			if typeName(l.conn.TypeMap(), oid) != "" {
				return oid
			}
			decl, ok := decls[oid]
			if !ok {
				return 0
			}
			visiting[oid] = true
			defer delete(visiting, oid)
			if decl.name == "citext" {
				return pgtype.TextOID
			}
			if decl.kind == "d" {
				base := baseOID(decl.base, visiting)
				if t, ok := l.conn.TypeMap().TypeForOID(base); ok {
					if _, array := t.Codec.(*pgtype.ArrayCodec); array {
						return 0
					}
				}
				return base
			}
			if decl.kind == "b" && decl.element != 0 {
				switch baseOID(decl.element, visiting) {
				case pgtype.TextOID:
					return pgtype.TextArrayOID
				case pgtype.NameOID:
					return pgtype.NameArrayOID
				case pgtype.VarcharOID:
					return pgtype.VarcharArrayOID
				case pgtype.BPCharOID:
					return pgtype.BPCharArrayOID
				case pgtype.Int8OID:
					return pgtype.Int8ArrayOID
				case pgtype.Int4OID:
					return pgtype.Int4ArrayOID
				case pgtype.Float8OID:
					return pgtype.Float8ArrayOID
				case pgtype.BoolOID:
					return pgtype.BoolArrayOID
				case pgtype.UUIDOID:
					return pgtype.UUIDArrayOID
				}
			}
			return 0
		}
		for _, oid := range missing {
			if base := baseOID(oid, map[uint32]bool{}); base != 0 {
				l.decodeTypes[oid] = base
			}
		}
	}
	out := make([]model.Column, len(fields))
	for i, f := range fields {
		name := typeName(l.conn.TypeMap(), f.DataTypeOID)
		if name == "" {
			name = l.names[f.DataTypeOID]
		}
		if name == "" {
			return nil, upstream(fmt.Errorf("PostgreSQL type OID %d not found", f.DataTypeOID))
		}
		out[i] = model.TypedColumn(f.Name, name)
	}
	return out, nil
}

func (l *lease) cell(field pgconn.FieldDescription, raw []byte) (any, error) {
	oid := field.DataTypeOID
	if base := l.decodeTypes[oid]; base != 0 {
		oid = base
	}
	return decodeCell(l.conn.TypeMap(), oid, field.Format, raw)
}
func rowJSONSize(raw [][]byte, fields []pgconn.FieldDescription) uint64 {
	n := uint64(2)
	for i, v := range raw {
		n += 3
		if v == nil {
			n += 4
			continue
		}
		size := min(uint64(len(v)), uint64(model.MaxCellChars))
		switch fields[i].DataTypeOID {
		case pgtype.TextOID, pgtype.VarcharOID, pgtype.BPCharOID, pgtype.NameOID, pgtype.JSONOID, pgtype.JSONBOID:
			n += size
		case pgtype.Int2OID, pgtype.Int4OID, pgtype.Int8OID, pgtype.BoolOID, pgtype.Float4OID, pgtype.Float8OID, pgtype.NumericOID, pgtype.TimestamptzOID, pgtype.TimestampOID, pgtype.DateOID, pgtype.TimeOID, pgtype.UUIDOID:
			n += max(size, 24)
		default:
			n += ((size + 2) / 3) * 4
		}
	}
	return n
}

type readOut struct {
	result model.QueryResult
	unread bool
	reader *pgconn.ResultReader
}

func readRows(ctx context.Context, l *lease, sql string, maxRows uint64, bounded bool, budget *model.ByteBudget) (readOut, error) {
	out := readOut{result: model.EmptyResult()}
	r := l.conn.PgConn().ExecParams(ctx, sql, nil, nil, nil, []int16{1})
	out.reader = r
	for r.NextRow() {
		fields := r.FieldDescriptions()
		raw := r.Values()
		if len(out.result.Columns) == 0 {
			columns, e := l.columns(ctx, fields)
			if e != nil {
				l.retire()
				return out, e
			}
			out.result.Columns = columns
		}
		if uint64(len(out.result.Rows)) >= maxRows {
			out.result.Truncated = true
			out.unread = true
			if bounded {
				for i := 0; i <= model.LeftoverDrainRows; i++ {
					if !r.NextRow() {
						out.unread = false
						break
					}
				}
			}
			break
		}
		if !budget.Charge(rowJSONSize(raw, fields)) && len(out.result.Rows) > 0 {
			out.result.Truncated = true
			reason := model.TruncatedBytes
			out.result.TruncatedReason = &reason
			out.unread = true
			break
		}
		row := make([]any, len(raw))
		for i, cell := range raw {
			value, e := l.cell(fields[i], cell)
			if e != nil {
				return out, upstream(e)
			}
			value, clipped := model.CapCellTracked(value)
			out.result.CellsTruncated = out.result.CellsTruncated || clipped
			row[i] = value
		}
		out.result.Rows = append(out.result.Rows, row)
	}
	if !out.unread {
		if _, e := r.Close(); e != nil {
			return out, upstream(e)
		}
	}
	return out, nil
}
func writeRows(ctx context.Context, l *lease, sql string) (model.QueryResult, error) {
	r := l.conn.PgConn().ExecParams(ctx, sql, nil, nil, nil, nil)
	for r.NextRow() {
	}
	tag, e := r.Close()
	if e != nil {
		return model.QueryResult{}, upstream(e)
	}
	n := uint64(tag.RowsAffected())
	out := model.MessageResult(fmt.Sprintf("%d row(s) affected", n))
	out.RowsAffected = &n
	return out, nil
}
func (d *Driver) Run(ctx context.Context, cfg model.Config, req model.QueryRequest) (model.QueryResult, error) {
	return d.RunTracked(ctx, cfg, req, &model.CancelToken{})
}
func (d *Driver) RunTracked(ctx context.Context, cfg model.Config, req model.QueryRequest, token *model.CancelToken) (model.QueryResult, error) {
	if e := cfg.Check(); e != nil {
		return model.QueryResult{}, e
	}
	ctx, cancel := cfg.Context(ctx)
	defer cancel()
	text := strings.TrimSpace(req.Statement)
	if text == "" {
		return model.QueryResult{}, invalid("empty statement")
	}
	spans := sqlutil.SplitStatements(text, sqlutil.Postgres)
	if len(spans) == 0 {
		// Ordinary execution preserves the native result/error for comment-only
		// requests. Governed execution has its own source empty-span rejection.
		var readOnly bool
		_ = json.Unmarshal(cfg.Params["__read_only_execution"], &readOnly)
		if readOnly {
			return model.QueryResult{}, invalid("empty statement")
		}
		spans = append(spans, sqlutil.StatementSpan{Text: text})
	}
	governed := false
	if raw := cfg.Params["__read_only_execution"]; raw != nil {
		_ = json.Unmarshal(raw, &governed)
	}
	maxRows := uint64(1000)
	if req.MaxRows != nil {
		maxRows = *req.MaxRows
	}
	single := len(spans) == 1
	timeout := req.TimeoutMS
	if timeout != nil && *timeout == 0 {
		timeout = nil
	}
	if single && !governed && !returnsRows(spans[0].Text) {
		timeout = nil
	}
	startedRun := time.Now()
	l, e := d.lease(ctx, cfg)
	if e != nil {
		return model.QueryResult{}, e
	}
	l.cancelToken = token
	defer l.release()
	retire := false
	for _, s := range spans {
		retire = retire || sqlutil.LeavesSessionState(s.Text)
	}
	defer func() {
		if retire {
			l.retire()
		}
	}()
	if governed {
		// Fetch the SQL backend PID inside the transaction setup round trip.
		// A proxy may supply a different PID in its protocol startup message.
		defer l.rollback()
		setup := governedBeginSQL(req.ScopeDatabase(), timeout) + "; SELECT pg_backend_pid()"
		if e = l.setup(ctx, setup, token); e != nil {
			return model.QueryResult{}, e
		}
	} else {
		if e = l.setup(ctx, sessionSetupSQL(req.ScopeDatabase(), timeout), token); e != nil {
			return model.QueryResult{}, e
		}
		if timeout != nil {
			defer func() {
				if retire {
					l.retire()
				} else {
					l.resetInBackground()
				}
			}()
		}
	}
	// This defer runs before rollback, reset or returning the checkout. A
	// controller already pinned to this PID must settle before it can be reused.
	defer token.RetireHandle()
	budget := model.DefaultByteBudget()
	results := make([]model.QueryResult, 0, len(spans))
	for i, s := range spans {
		started := time.Now()
		var result model.QueryResult
		var err error
		if governed || returnsRows(s.Text) {
			offset := (*uint64)(nil)
			if single {
				offset = req.Offset
			}
			limited, limitErr := sqlutil.InjectRowLimitWithParser(ctx, d.parser, s.Text, plusOne(maxRows), offset)
			var out readOut
			re := limitErr
			if re == nil {
				out, re = readRows(ctx, l, limited.SQL, maxRows, limited.Limited, budget)
			}
			result, err = out.result, re
			if out.unread {
				if i == len(spans)-1 {
					l.retire()
				} else {
					_, ce := out.reader.Close()
					if err == nil {
						err = upstream(ce)
					}
				}
			}
			if single && limited.Limited {
				v := maxRows
				result.AutoLimited = &v
			}
		} else {
			result, err = writeRows(ctx, l, s.Text)
		}
		if err != nil {
			if !single && !governed {
				results = append(results, model.ErroredBatchEntry(model.StatementPreview(s.Text), err.Error()))
				break
			}
			return model.QueryResult{}, err
		}
		result.Stats.DurationMS = uint64(time.Since(started) / time.Millisecond)
		result.Stats.RowCount = uint64(len(result.Rows))
		if !single {
			preview := model.StatementPreview(s.Text)
			result.Statement = &preview
		}
		results = append(results, result)
		if l.retired && i < len(spans)-1 {
			return model.QueryResult{}, upstream(fmt.Errorf("native session retired before batch completed"))
		}
	}
	if e := cfg.Check(); e != nil {
		return model.QueryResult{}, e
	}
	if single && !governed && len(results) > 0 {
		results[0].Stats.DurationMS = uint64(time.Since(startedRun) / time.Millisecond)
	}
	return model.FoldBatchResults(results), nil
}

func (d *Driver) Cancel(ctx context.Context, cfg model.Config, handle model.QueryHandle) error {
	if handle.Kind != model.PostgresBackendPID {
		return nil
	}
	p, ok := d.pools.GetReady(cfg.CacheKey())
	if !ok {
		return nil
	}
	ref := p.pin()
	if ref == nil {
		return nil
	}
	defer ref.release()
	ctx, cancel := context.WithTimeout(ctx, acquireTimeout)
	defer cancel()
	idle := p.pool.AcquireAllIdle(ctx)
	if len(idle) > 0 {
		c := idle[0]
		for _, other := range idle[1:] {
			other.Release()
		}
		defer c.Release()
		_, _ = c.Exec(ctx, sqlCancelBackend, handle.PID)
		return nil
	}
	c, e := pgx.ConnectConfig(ctx, p.pool.Config().ConnConfig.Copy())
	if e == nil {
		_, _ = c.Exec(ctx, sqlCancelBackend, handle.PID)
		_ = c.Close(ctx)
	}
	return nil
}
