package main

import (
	"context"
	"path/filepath"

	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/clickhouse"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/exporter"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
)

type clickHouseExport struct {
	Socket    string             `json:"socket"`
	Nonce     string             `json:"nonce"`
	Statement string             `json:"statement"`
	Node      *string            `json:"node"`
	Format    model.ExportFormat `json:"format"`
}

func streamClickHouseExport(ctx context.Context, driver *clickhouse.Driver, config model.Config, request *clickHouseExport) (model.ExportCounts, error) {
	if request == nil || !filepath.IsAbs(request.Socket) || len(request.Nonce) != 26 {
		return model.ExportCounts{}, clickHouseInvalid("invalid ClickHouse export destination")
	}
	switch request.Format {
	case model.CSV, model.CSVWithNames, model.JSON:
	default:
		return model.ExportCounts{}, clickHouseInvalid("unsupported ClickHouse worker export format")
	}

	socket, closeSocket, err := connectExportSocket(ctx, request.Socket, request.Nonce)
	if err != nil {
		return model.ExportCounts{}, clickHouseExportChannelError()
	}
	defer closeSocket()

	return driver.ExportReadOnlyHTTP(ctx, config, request.Statement, request.Node, request.Format, exporter.NewDirectWriter(socket))
}

func clickHouseExportChannelError() error {
	return core.Error{Kind: core.Upstream, Detail: "ClickHouse export channel unavailable"}
}
