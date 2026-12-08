package daemon

import (
	"context"
	"errors"
	"otto/internal/config"
	"otto/internal/dbdrivers/rawtransfer"
	"otto/internal/state"
)

type nativeCLISelection interface {
	SelectedClickHouseArtifact(context.Context) (string, error)
}
type nativeCLISelectedFactory func(context.Context, string, string, int64) (rawtransfer.NativeCLITransferOptions, error)

func databaseNativeCLISelection(ctx context.Context, store *state.Store, selected nativeCLISelection, options BootOptions, factory nativeCLISelectedFactory) (*rawtransfer.NativeCLITransferOptions, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if options.NativeCLITransfers != nil {
		out := *options.NativeCLITransfers
		out.QualifiedFormats = append([]rawtransfer.FormatInfo{}, out.QualifiedFormats...)
		return &out, nil
	}
	if selected == nil {
		return nil, nil
	}
	binary, e := selected.SelectedClickHouseArtifact(ctx)
	if e != nil || binary == "" {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, nil
	}
	maximum := options.TransferSpoolBytes
	if maximum == 0 {
		maximum = config.DefaultTransferSpoolBytes
	}
	if maximum < 0 {
		return nil, errors.New("native transfer artifact budget must be positive")
	}
	spool, e := ownedStateScratchDirectory(ctx, store, "clickhouse-native-client", "ClickHouse native format client")
	if e != nil {
		return nil, e
	}
	qualified, e := factory(ctx, binary, spool, maximum)
	if e != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, nil
	}
	return &qualified, nil
}
