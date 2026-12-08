package clickhouse

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"github.com/ClickHouse/ch-go/proto"
	"io"
	"otto/internal/dbdrivers/rawtransfer"
)

// NativeFileLimits are explicit caller budgets, not new query-transport limits.
// MaxAllocationBytes bounds requested individual read/string/vector growth;
// it is not a total heap/RSS quota. Native file framing is identity/revision0.
type NativeFileLimits = rawtransfer.NativeFileLimits

func validateNativeFileLimits(l NativeFileLimits) error {
	if l.MaxColumns <= 0 || l.MaxRowsPerBlock <= 0 || l.MaxElements <= 0 || l.MaxAllocationBytes < 32 || l.MaxBytes <= 0 {
		return fmt.Errorf("clickhouse: Native file requires positive explicit limits")
	}
	return nil
}
func countNativeFileLimit(l *NativeFileLimits, n uint64) (int, error) {
	if l != nil && (n > uint64(l.MaxElements) || n > uint64(l.MaxAllocationBytes/32)) {
		return 0, fmt.Errorf("clickhouse: Native file element/allocation limit exceeded: %d", n)
	}
	return bulkCount(n)
}
func (c *NativeColumn) checkedCount(n uint64) (int, error) {
	return countNativeFileLimit(c.fileLimits, n)
}
func (c *NativeColumn) fileChild(ty proto.ColumnType) (*NativeColumn, error) {
	return newBulkColumnLimited(ty, c.depth+1, c.fileLimits)
}

// NativeFileDecoder borrows input. The caller owns cancellation of a blocked
// input Read (e.g. by closing its owned request body). No goroutine is detached.
// Returned vectors are borrowed until the next Next call. EOF is file framing,
// never proof that a later database write or transfer has completed.
type NativeFileDecoder struct {
	buffer   *bufio.Reader
	reader   *proto.Reader
	result   *nativeBulkResult
	limits   NativeFileLimits
	input    *nativeFileInput
	terminal error
}
type nativeFileInput struct {
	r          io.Reader
	max, count int64
	ctx        context.Context
}

func (r *nativeFileInput) Read(p []byte) (int, error) {
	if e := r.ctx.Err(); e != nil {
		return 0, e
	}
	remaining := r.max - r.count
	if remaining < 0 {
		return 0, fmt.Errorf("clickhouse: Native file byte limit exceeded")
	}
	if int64(len(p)) > remaining {
		// remaining is smaller than len(p), so the one-byte EOF probe
		// cannot overflow even when MaxBytes is MaxInt64.
		p = p[:remaining+1]
	}
	n, e := r.r.Read(p)
	r.count += int64(n)
	if r.count > r.max {
		return n, fmt.Errorf("clickhouse: Native file byte limit exceeded")
	}
	return n, e
}
func NewNativeFileDecoder(input io.Reader, limits NativeFileLimits) (*NativeFileDecoder, error) {
	if input == nil {
		return nil, fmt.Errorf("clickhouse: Native file reader required")
	}
	if e := validateNativeFileLimits(limits); e != nil {
		return nil, e
	}
	in := &nativeFileInput{r: input, max: limits.MaxBytes, ctx: context.Background()}
	buffer := bufio.NewReaderSize(in, 128*1024)
	reader := proto.NewReader(buffer)
	reader.SetAllocationLimit(limits.MaxAllocationBytes)
	return &NativeFileDecoder{buffer: buffer, reader: reader, result: &nativeBulkResult{fileLimits: &limits}, limits: limits, input: in}, nil
}

type nativeFileResult struct{ decoder *NativeFileDecoder }

func (r nativeFileResult) DecodeResult(reader *proto.Reader, version int, b proto.Block) error {
	l := r.decoder.limits
	if b.Columns > l.MaxColumns || b.Rows > l.MaxRowsPerBlock {
		return fmt.Errorf("clickhouse: Native file block column/row limit exceeded")
	}
	if _, e := countNativeFileLimit(&l, uint64(b.Rows)); e != nil {
		return e
	}
	return r.decoder.result.DecodeResult(reader, version, b)
}
func (d *NativeFileDecoder) Next(ctx context.Context) (NativeBlock, error) {
	if e := ctx.Err(); e != nil {
		return NativeBlock{}, e
	}
	if d.terminal != nil {
		return NativeBlock{}, d.terminal
	}
	d.input.ctx = ctx
	if _, e := d.buffer.Peek(1); e != nil {
		d.terminal = e
		return NativeBlock{}, e
	}
	var block proto.Block
	e := block.DecodeRawBlock(d.reader, 0, nativeFileResult{d})
	if e == nil && d.input.count > d.limits.MaxBytes {
		e = fmt.Errorf("clickhouse: Native file byte limit exceeded")
	}
	if e == nil && block.Columns == 0 {
		e = fmt.Errorf("clickhouse: Native file block requires a typed schema")
	}
	if e == nil {
		e = validateNativeBlock(d.result.Block())
	}
	if e != nil {
		if errors.Is(e, io.EOF) {
			e = fmt.Errorf("clickhouse: truncated Native file: %w", io.ErrUnexpectedEOF)
		}
		d.terminal = e
		return NativeBlock{}, e
	}
	return d.result.Block(), nil
}

type NativeFileEncoder struct {
	writer   io.Writer
	limits   NativeFileLimits
	bytes    int64
	schema   [][2]string
	terminal error
}

func NewNativeFileEncoder(writer io.Writer, limits NativeFileLimits) (*NativeFileEncoder, error) {
	if writer == nil {
		return nil, fmt.Errorf("clickhouse: Native file writer required")
	}
	if e := validateNativeFileLimits(limits); e != nil {
		return nil, e
	}
	return &NativeFileEncoder{writer: writer, limits: limits}, nil
}
func (e *NativeFileEncoder) Write(ctx context.Context, b NativeBlock) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if e.terminal != nil {
		return e.terminal
	}
	if err := validateNativeBlock(b); err != nil {
		return err
	}
	if len(b.Columns) > e.limits.MaxColumns || b.Rows > e.limits.MaxRowsPerBlock {
		return fmt.Errorf("clickhouse: Native file block column/row limit exceeded")
	}
	if _, err := countNativeFileLimit(&e.limits, uint64(b.Rows)); err != nil {
		return err
	}
	schema := make([][2]string, len(b.Columns))
	for i, c := range b.Columns {
		schema[i] = [2]string{c.Name, string(c.Data.Type())}
		if len(c.Name) > e.limits.MaxAllocationBytes || len(schema[i][1]) > e.limits.MaxAllocationBytes {
			return fmt.Errorf("clickhouse: Native file header allocation limit exceeded")
		}
		if _, err := newBulkColumnLimited(c.Data.Type(), 0, &e.limits); err != nil {
			return err
		}
		if e.schema != nil && (len(e.schema) != len(schema) || e.schema[i] != schema[i]) {
			return fmt.Errorf("clickhouse: Native file schema changed")
		}
	}
	var buffer proto.Buffer
	if err := (proto.Block{Columns: len(b.Columns), Rows: b.Rows}).EncodeRawBlock(&buffer, 0, b.Columns); err != nil {
		return err
	}
	if int64(len(buffer.Buf)) > e.limits.MaxBytes-e.bytes {
		return fmt.Errorf("clickhouse: Native file byte limit exceeded")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	n, err := e.writer.Write(buffer.Buf)
	e.bytes += int64(n)
	if err == nil && n != len(buffer.Buf) {
		err = io.ErrShortWrite
	}
	if err != nil {
		e.terminal = err
		return err
	}
	e.schema = schema
	return nil
}
