package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"path/filepath"

	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/postgres"
)

type postgresRowExport struct {
	Socket    string  `json:"socket"`
	Nonce     string  `json:"nonce"`
	Statement string  `json:"statement"`
	Node      *string `json:"node"`
	MaxRows   *uint64 `json:"max_rows"`
}

func streamPostgresExport(ctx context.Context, driver *postgres.Driver, cfg model.Config, req *postgresRowExport) (postgres.ExportRowResult, error) {
	if req == nil || !filepath.IsAbs(req.Socket) || len(req.Nonce) != 26 ||
		string(cfg.Params["__read_only_execution"]) != "true" {
		return postgres.ExportRowResult{}, postgresInvalid("invalid PostgreSQL row export request")
	}
	socket, closeSocket, err := connectExportSocket(ctx, req.Socket, req.Nonce)
	if err != nil {
		return postgres.ExportRowResult{}, postgresExportChannelError()
	}
	defer closeSocket()
	frames := newPostgresFrameWriter(socket)
	return driver.StreamExportRows(ctx, cfg, req.Statement, req.Node, req.MaxRows,
		func(columns []string) error { return frames.write(columns) },
		func(row []any) error { return frames.write(row) })
}

const reusablePostgresFrameCapacity = 64 * 1024

// postgresFrameWriter reuses encoded storage within one synchronous export.
// Larger frames still use the existing transport limit without retaining a
// large backing array across later rows.
type postgresFrameWriter struct {
	socket  io.Writer
	body    bytes.Buffer
	encoder *json.Encoder
	prefix  [4]byte
}

func newPostgresFrameWriter(socket io.Writer) *postgresFrameWriter {
	frames := &postgresFrameWriter{socket: socket}
	frames.encoder = json.NewEncoder(&frames.body)
	return frames
}

func (f *postgresFrameWriter) write(value any) error {
	if f.body.Cap() > reusablePostgresFrameCapacity {
		f.body = bytes.Buffer{}
	} else {
		f.body.Reset()
	}
	err := f.encoder.Encode(value)
	encoded := f.body.Bytes()
	if err != nil || len(encoded) <= 1 || len(encoded)-1 > postgres.MaxExportRowFrame {
		return core.Error{Kind: core.PayloadTooLarge, Detail: "PostgreSQL export row exceeds private channel limit"}
	}
	// Encoder appends a newline. The existing length-prefixed wire excludes it.
	payload := encoded[:len(encoded)-1]
	binary.BigEndian.PutUint32(f.prefix[:], uint32(len(payload)))
	for _, part := range [][]byte{f.prefix[:], payload} {
		if n, err := f.socket.Write(part); err != nil || n != len(part) {
			return postgresExportChannelError()
		}
	}
	return nil
}

func postgresExportChannelError() error {
	return core.Error{Kind: core.Upstream, Detail: "PostgreSQL export channel unavailable"}
}
