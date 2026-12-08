package redis

import (
	"context"
	"fmt"
	"strings"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
)

const watchValueMaxBytes = 64 * 1024

// WatchKeys returns [key, type, value preview, TTL] rows for the specified
// key prefix or glob. A missing key or a preview error does not stop the watch.
func (d *Driver) WatchKeys(ctx context.Context, cfg model.Config, keyspace model.NodePath, object string, limit int) ([][]any, error) {
	raw := keyspace.Get("kdb")
	if raw == nil {
		return nil, invalid("redis: expected a keyspace node (kdb:<n>)")
	}
	db, ok := parseDB(*raw)
	if !ok {
		return nil, invalid("redis: expected a keyspace node (kdb:<n>)")
	}
	if limit < 0 {
		return nil, invalid("redis: watch row limit must be non-negative")
	}
	ctx, cancel := cfg.Context(ctx)
	defer cancel()
	conn, release, err := d.metadata(ctx, cfg, db)
	if err != nil {
		return nil, err
	}
	defer release()

	pattern := watchPattern(object)
	keys, _, err := scanKeys(ctx, conn, &pattern, limit)
	if err != nil {
		return nil, upstream(err)
	}

	headers := make([][][]byte, 0, len(keys)*3)
	unique := make([]string, 0, len(keys))
	seen := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		if _, duplicate := seen[key]; duplicate {
			continue
		}
		seen[key] = struct{}{}
		unique = append(unique, key)
		headers = append(headers, command("TYPE", key), command("TTL", key), command("MEMORY", "USAGE", key, "SAMPLES", "5"))
	}
	if len(headers) == 0 {
		return [][]any{}, nil
	}
	replies, err := conn.pipeline(ctx, headers)
	if err != nil {
		return nil, upstream(err)
	}

	rows := make([][]any, 0, len(unique))
	previewCommands := make([][][]byte, 0, len(unique))
	type pendingPreview struct {
		row  []any
		kind string
	}
	previews := make([]pendingPreview, 0, len(unique))
	for i, key := range unique {
		kind, ok := replies[i*3].stringValue()
		if !ok {
			kind = "unknown"
		}
		ttl, ok := replies[i*3+1].integer()
		if !ok || ttl == -2 || kind == "none" {
			continue
		}
		bytes, hasBytes := replies[i*3+2].integer()
		row := []any{key, kind, nil, ttl}
		rows = append(rows, row)
		switch {
		case kind != "string" && hasBytes && bytes > watchValueMaxBytes:
			row[2] = fmt.Sprintf("(%d bytes, too large to preview)", bytes)
		case kind == "ReJSON-RL" && !hasBytes:
			row[2] = "(size unknown, not previewed)"
		default:
			if preview := watchPreviewCommand(key, kind); preview != nil {
				previewCommands = append(previewCommands, command(preview...))
				previews = append(previews, pendingPreview{row: row, kind: kind})
			}
		}
	}
	if len(previewCommands) == 0 {
		return rows, nil
	}
	replies, err = conn.pipeline(ctx, previewCommands)
	if err != nil {
		return nil, upstream(err)
	}
	for i, item := range previews {
		item.row[2] = watchPreview(item.kind, replies[i])
	}
	return rows, nil
}

func watchPattern(object string) string {
	object = strings.TrimSpace(object)
	if strings.ContainsAny(object, "*?[") {
		return object
	}
	return globEscape(object) + "*"
}

func watchPreviewCommand(key, kind string) []string {
	switch kind {
	case "string":
		return []string{"GETRANGE", key, "0", "16383"}
	case "hash":
		return []string{"HSCAN", key, "0", "COUNT", "50"}
	case "set":
		return []string{"SSCAN", key, "0", "COUNT", "50"}
	default:
		return rangeCommand(key, kind)
	}
}

func watchPreview(kind string, v value) any {
	v = v.unwrap()
	if v.serverError() != nil {
		return nil
	}
	switch kind {
	case "hash", "set":
		if v.kind != '*' || len(v.items) != 2 {
			return nil
		}
		items := v.items[1].unwrap()
		if items.kind != '*' {
			return nil
		}
		return previewItems(items.items, kind == "hash")
	case "ReJSON-RL":
		return model.CapCell(valueJSON(v))
	default:
		return valueJSON(v)
	}
}
