package clickhouse

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"otto/internal/dbdrivers/model"
	"otto/internal/sqlast"
)

// NativeFileTransferOptions is an explicit host opt-in. The host owns the
// existing private spool directory; only newly created files are removed.
// Query-transport limits and advertised capabilities are unaffected.
type NativeFileTransferOptions struct {
	SpoolDirectory string
	Limits         NativeFileLimits
}

func NewWithNativeFiles(parser sqlast.Parser, options NativeFileTransferOptions) (*Driver, error) {
	if err := validateNativeFileLimits(options.Limits); err != nil {
		return nil, err
	}
	if options.SpoolDirectory == "" {
		return nil, errors.New("clickhouse: owned Native file spool directory required")
	}
	info, err := os.Stat(options.SpoolDirectory)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("clickhouse: Native file spool root is not a directory")
	}
	d, err := New(parser)
	if err != nil {
		return nil, err
	}
	d.nativeFiles = &options
	return d, nil
}
func nativeFileTransferOptions(options RawOptions) error {
	if options.NativeAssets != nil && len(options.NativeAssets.Bindings) > 0 {
		return errors.New("clickhouse: Native file codec does not interpret native client asset bindings")
	}
	if !strings.EqualFold(options.Format, "Native") {
		return errors.New("clickhouse: native transport file codec supports only Native format")
	}
	if len(options.Settings) != 0 {
		return errors.New("clickhouse: Native file format settings are unsupported")
	}
	for _, encoding := range []string{options.InputEncoding, options.OutputEncoding} {
		if encoding != "" && !strings.EqualFold(encoding, "identity") {
			return errors.New("clickhouse: Native file codec supports only identity artifact encoding")
		}
	}
	return nil
}
func joinedNativeFileInput(ctx context.Context, owned *rawUploadBody) func() {
	joined := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { _ = owned.Close(); close(joined) })
	return func() {
		if !stop() {
			<-joined
		}
	}
}
func (d *Driver) nativeFileImport(caller context.Context, cfg model.Config, req RawImportRequest, input io.ReadCloser) (out RawResult, err error) {
	out.QueryID = rawQueryID(req.Options.QueryID)
	owned := &rawUploadBody{source: input}
	defer owned.Close()
	if err = nativeFileTransferOptions(req.Options); err != nil {
		return out, err
	}
	if req.Table == "" {
		return out, errors.New("clickhouse: native import table is required")
	}
	if boolParam(cfg, "__read_only_execution") {
		return out, errors.New("clickhouse: raw import is forbidden by read-only execution")
	}
	if err = cfg.Check(); err != nil {
		return out, err
	}
	ctx, cancel := cfg.Context(caller)
	defer cancel()
	if err = ctx.Err(); err != nil {
		return out, err
	}
	join := joinedNativeFileInput(ctx, owned)
	defer join()
	file, err := os.CreateTemp(d.nativeFiles.SpoolDirectory, "native-file-")
	if err != nil {
		return out, err
	}
	defer func() { _ = file.Close(); _ = os.Remove(file.Name()) }()
	// Tee only through the bounded existing decoder: no second unbounded copy
	// loop, detached reader, row materialization, or target connection before EOF.
	dec, err := NewNativeFileDecoder(io.TeeReader(input, file), d.nativeFiles.Limits)
	if err != nil {
		return out, err
	}
	var schema [][2]string
	for {
		block, e := dec.Next(ctx)
		if e == io.EOF {
			break
		}
		if e != nil {
			return out, e
		}
		if schema == nil {
			schema = make([][2]string, len(block.Columns))
			for i, c := range block.Columns {
				schema[i] = [2]string{c.Name, string(c.Data.Type())}
			}
		}
		if len(schema) != len(block.Columns) {
			return out, errors.New("clickhouse: Native file schema column count changed")
		}
		if len(req.Columns) > 0 && len(req.Columns) != len(schema) {
			return out, errors.New("clickhouse: native import column list differs from block schema")
		}
		for i, c := range block.Columns {
			if c.Name != schema[i][0] || string(c.Data.Type()) != schema[i][1] {
				return out, errors.New("clickhouse: Native file schema changed")
			}
			if len(req.Columns) > 0 && req.Columns[i] != c.Name {
				return out, errors.New("clickhouse: native import column order differs from block schema")
			}
		}
	}
	if schema == nil {
		return out, errors.New("clickhouse: Native file requires an initial typed schema block")
	}
	if err = owned.Close(); err != nil {
		return out, err
	}
	size, err := file.Seek(0, io.SeekCurrent)
	if err != nil {
		return out, err
	}
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		return out, err
	}
	dec, err = NewNativeFileDecoder(file, d.nativeFiles.Limits)
	if err != nil {
		return out, err
	}
	out, err = d.NativeImportBlocks(ctx, cfg, NativeImportRequest{Database: req.Database, Table: req.Table, Columns: req.Columns, QueryID: out.QueryID}, dec.Next)
	n := uint64(size)
	out.Bytes = &n
	return out, err
}
func (d *Driver) nativeFileExport(caller context.Context, cfg model.Config, req RawExportRequest, dst io.Writer) (out RawResult, err error) {
	out.QueryID = rawQueryID(req.Options.QueryID)
	if err = nativeFileTransferOptions(req.Options); err != nil {
		return out, err
	}
	if dst == nil {
		return out, fmt.Errorf("clickhouse: raw export writer is required")
	}
	enc, err := NewNativeFileEncoder(dst, d.nativeFiles.Limits)
	if err != nil {
		return out, err
	}
	out, err = d.nativeExportBlocks(caller, cfg, NativeExportRequest{Database: req.Database, Statement: req.Statement, QueryID: out.QueryID}, enc.Write, &d.nativeFiles.Limits)
	n := uint64(enc.bytes)
	out.Bytes = &n
	return out, err
}
