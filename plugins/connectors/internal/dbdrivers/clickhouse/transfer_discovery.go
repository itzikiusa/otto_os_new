package clickhouse

import (
	"context"
	"fmt"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
)

const discoverFormatsSQL = "SELECT name, is_input, is_output FROM system.formats ORDER BY name"

// DiscoverFormats reads the current server catalog on the configured transport.
// A catalog error is never replaced with a locally invented format allowlist.
func (d *Driver) DiscoverFormats(ctx context.Context, cfg model.Config) ([]FormatInfo, error) {
	run, cancel := cfg.Context(ctx)
	defer cancel()
	if e := cfg.Check(); e != nil {
		return nil, e
	}
	var rows rawRows
	var e error
	if transportFor(cfg) == transportHTTP {
		// This query is a fixed application literal, with no untrusted SQL to rewrite.
		// The native protocol returns typed columns without a FORMAT suffix.
		var conn *httpConnection
		conn, e = d.rawHTTPConnection(run, cfg)
		if e == nil {
			var body string
			body, e = conn.queryRaw(run, discoverFormatsSQL+" FORMAT JSONCompact")
			if e == nil {
				rows, e = decodeJSONReply(body)
			}
		}
	} else {
		rows, e = d.connections.nativeRows(run, cfg, discoverFormatsSQL, queryOptions{})
	}
	if e != nil {
		return nil, upstream(e)
	}
	formats := make([]FormatInfo, 0, len(rows.Data))
	seen := map[string]bool{}
	for _, row := range rows.Data {
		if len(row) != 3 {
			return nil, fmt.Errorf("clickhouse: malformed system.formats row")
		}
		name, ok := row[0].(string)
		input, validInput := formatFlag(row[1])
		output, validOutput := formatFlag(row[2])
		if !ok || name == "" || seen[name] || !validInput || !validOutput {
			return nil, fmt.Errorf("clickhouse: malformed system.formats catalog")
		}
		seen[name] = true
		formats = append(formats, FormatInfo{Name: name, Input: input, Output: output})
	}
	return formats, nil
}
func formatFlag(v any) (bool, bool) {
	if b, ok := v.(bool); ok {
		return b, true
	}
	n, ok := sourceUnsigned(v)
	if !ok || n > 1 {
		return false, false
	}
	return n == 1, true
}
