package clickhouse

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"strconv"
	"time"

	ch "github.com/ClickHouse/ch-go"
	"github.com/ClickHouse/ch-go/proto"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
)

func nativeConnect(ctx context.Context, cfg model.Config) (*ch.Client, error) {
	options := ch.Options{Address: hostPort(cfg.Host, cfg.Port), User: stringValue(cfg.User), Password: stringValue(cfg.Password), Database: stringValue(cfg.Database), ReadTimeout: ch.NoTimeout, Compression: ch.CompressionLZ4, PreserveEmptyUser: true, PreserveEmptyDatabase: true, Dialer: &net.Dialer{}, HandshakeTimeout: time.Duration(math.MaxInt64)}
	if cfg.User == nil {
		options.User = "default"
	}
	if cfg.TLS.Enabled() || cfg.Port%10000 == 9440 {
		tlsConfig, e := tlsConfigFor(cfg, true)
		if e != nil {
			return nil, e
		}
		options.TLS = tlsConfig
	}
	client, e := ch.Dial(ctx, options)
	if e != nil {
		return nil, e
	}
	if e = configureNative(ctx, client, cfg); e != nil {
		client.Close()
		return nil, e
	}
	return client, nil
}
func configureNative(ctx context.Context, client *ch.Client, cfg model.Config) error {
	timezone := stringValue(cfg.ParamString("timezone"))
	if timezone == "" {
		timezone = "UTC"
	}
	e := client.Do(ctx, ch.Query{AuxiliaryResult: newNativeResult(nil), Body: "SET session_timezone = '" + escape(timezone) + "'"})
	if e != nil {
		exception, ok := ch.AsException(e)
		if !ok || int(exception.Code) != 164 {
			return e
		}
		rows, probeErr := nativeQuery(ctx, client, "SELECT toUInt8(getSetting('readonly')) AS mode, timezone() AS timezone", nil)
		if probeErr != nil {
			return probeErr
		}
		if len(rows.Data) == 1 && len(rows.Data[0]) >= 2 && nativeMode(rows.Data[0][0]) == 1 && rows.Data[0][1] == timezone {
			return nil
		}
		return e
	}
	if boolParam(cfg, "__read_only_execution") {
		rows, e := nativeQuery(ctx, client, "SELECT toUInt8(getSetting('readonly')) AS mode", nil)
		if e != nil {
			return e
		}
		if len(rows.Data) != 1 || len(rows.Data[0]) == 0 {
			return fmt.Errorf("clickhouse: native readonly probe returned no mode")
		}
		if nativeMode(rows.Data[0][0]) != 1 {
			return client.Do(ctx, ch.Query{AuxiliaryResult: newNativeResult(nil), Body: "SET readonly=2"})
		}
	}
	return nil
}
func nativeMode(v any) int {
	switch v := v.(type) {
	case uint8:
		return int(v)
	case uint64:
		return int(v)
	case int64:
		return int(v)
	case string:
		n, _ := strconv.Atoi(v)
		return n
	default:
		return -1
	}
}

var errNativePartial = errors.New("clickhouse: interactive native result budget reached")

// nativeQuery receives every native block/error before success. A client whose
// callback stops early is discarded, so its unread packets cannot reach a later
// statement in a sequential session.
func nativeQuery(ctx context.Context, client *ch.Client, sql string, cap *uint64) (rawRows, error) {
	location, e := time.LoadLocation(client.ServerInfo().Timezone)
	if e != nil {
		location = time.UTC
	}
	result := newNativeResult(location)
	out := rawRows{Meta: []model.Column{}, Data: [][]any{}, Prepared: cap != nil}
	budget := model.DefaultByteBudget()
	e = client.Do(ctx, ch.Query{AuxiliaryResult: newNativeResult(nil), Body: sql, Result: result, OnResult: func(ctx context.Context, block proto.Block) error {
		if len(out.Meta) == 0 {
			out.Meta = append(out.Meta, result.Columns...)
		}
		for i := 0; i < block.Rows; i++ {
			if cap != nil && uint64(len(out.Data)) >= *cap {
				out.Partial = true
				return errNativePartial
			}
			row := result.Row(i)
			if cap != nil {
				var size uint64
				for j, v := range row {
					value, clipped := model.CapCellTracked(v)
					row[j] = value
					out.CellsTruncated = out.CellsTruncated || clipped
					size += model.ApproxJSONLen(value) + 1
				}
				if !budget.Charge(size) && len(out.Data) > 0 {
					out.TruncatedBytes = true
					out.Partial = true
					return errNativePartial
				}
			}
			out.Data = append(out.Data, row)
		}
		return nil
	}})
	if errors.Is(e, errNativePartial) {
		client.Close()
		return out, nil
	}
	if e != nil {
		return rawRows{}, e
	}
	if client.IsClosed() {
		return rawRows{}, fmt.Errorf("clickhouse: native connection closed before result completed")
	}
	return out, nil
}
