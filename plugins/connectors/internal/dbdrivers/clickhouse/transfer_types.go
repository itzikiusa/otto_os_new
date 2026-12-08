package clickhouse

import (
	"context"
	"io"

	"github.com/ClickHouse/ch-go/proto"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
)

// TransferDriver is a ClickHouse-only extension. The ordinary model.Driver and
// its source six-format cell exporter remain separate. This interface freezes
// the new service/transport boundary; it does not certify an implementation.
type TransferDriver interface {
	DiscoverFormats(context.Context, model.Config) ([]FormatInfo, error)
	RawCapabilities(context.Context, model.Config) (RawCapabilities, error)
	RawImport(context.Context, model.Config, RawImportRequest, io.ReadCloser) (RawResult, error)
	RawExport(context.Context, model.Config, RawExportRequest, io.Writer) (RawResult, error)
	NativeImportBlocks(context.Context, model.Config, NativeImportRequest, NativeProducer) (RawResult, error)
	NativeExportBlocks(context.Context, model.Config, NativeExportRequest, NativeConsumer) (RawResult, error)
}

type FormatInfo struct {
	Name          string
	Input, Output bool
}

type RawCapabilities struct {
	Transport                                            string
	Import, Export, NativeBlocks, NativeFormats, Framing bool
	Reasons                                              []string
}

// Settings are scalar server format settings. The implementation must reject
// authentication, scope, readonly and other service-owned control overrides.
// Encoding denotes artifact compression, independently of protocol compression.
type RawOptions struct {
	Format                        string
	Settings                      map[string]string
	InputEncoding, OutputEncoding string
	QueryID                       string
}

type RawImportRequest struct {
	Database string
	Table    string
	Columns  []string
	Options  RawOptions
}

type RawExportRequest struct {
	Database  string
	Statement string
	Options   RawOptions
}

type RawResult struct {
	// Bytes counts exact artifact bytes. Native-only operations may leave it nil
	// rather than misrepresent network-compressed or encoded block bytes.
	Bytes   *uint64
	Rows    *uint64
	QueryID string
	// Completion is "framed-final-progress", "tagged-http-eof", or
	// "native-end-of-stream" only after
	// verified success. A missing terminator or late exception remains an error.
	Completion string
}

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
