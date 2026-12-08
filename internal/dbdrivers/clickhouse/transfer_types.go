package clickhouse

import (
	"context"

	"github.com/ClickHouse/ch-go/proto"
	"otto/internal/dbdrivers/model"
	"otto/internal/dbdrivers/rawtransfer"
)

// TransferDriver extends rawtransfer.Driver with ClickHouse Native block streaming.
type TransferDriver interface {
	rawtransfer.Driver
	NativeImportBlocks(context.Context, model.Config, NativeImportRequest, NativeProducer) (RawResult, error)
	NativeExportBlocks(context.Context, model.Config, NativeExportRequest, NativeConsumer) (RawResult, error)
}

type FormatInfo = rawtransfer.FormatInfo
type FileFormatCapability = rawtransfer.FileFormatCapability
type RawCapabilities = rawtransfer.RawCapabilities
type RawOptions = rawtransfer.RawOptions
type RawImportRequest = rawtransfer.RawImportRequest
type RawExportRequest = rawtransfer.RawExportRequest
type RawResult = rawtransfer.RawResult

// NativeBlock preserves typed vectors and metadata; consumers must finish with
// buffers before returning. The producer retains buffers until the next call.
// No row/cell/JSON conversion is part of this boundary.
type NativeBlock struct {
	Columns proto.Input
	Rows    int
}
type NativeProducer func(context.Context) (NativeBlock, error) // io.EOF terminates.
type NativeConsumer func(context.Context, NativeBlock) error

type NativeImportRequest struct {
	Database string
	Table    string
	Columns  []string
	QueryID  string
	Settings map[string]string
}
type NativeExportRequest struct {
	Database  string
	Statement string
	QueryID   string
	Settings  map[string]string
}

// The extension is backed by concrete HTTP and typed-native operations.
var _ TransferDriver = (*Driver)(nil)
