package clickhouse

import (
	"fmt"

	"github.com/ClickHouse/ch-go/proto"
	"github.com/ClickHouse/clickhouse-go/v2/lib/chcol"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/sqlutil"
)

// JSON object paths own recursive columns. Using an external JSON.Row() would
// already flatten Map keys and overflow DateTime64 before normalization starts.
func (c *nativeColumn) jsonState(r *proto.Reader) error {
	version, e := r.UInt64()
	if e != nil {
		return e
	}
	c.jsonVersion = version
	switch version {
	case 1:
		return nil // JSON text serialization.
	case 0, 3:
	default:
		return fmt.Errorf("clickhouse: unsupported JSON serialization version %d", version)
	}
	if version == 0 {
		if _, e = r.UVarInt(); e != nil {
			return e
		}
	} // Legacy max_dynamic_paths.
	count, e := r.UVarInt()
	if e != nil {
		return e
	}
	if count > 100_000_000 {
		return fmt.Errorf("clickhouse: suspicious JSON path count")
	}
	c.children = c.children[:c.jsonTyped]
	c.jsonPaths = c.jsonPaths[:c.jsonTyped]
	seen := map[string]bool{}
	for _, path := range c.jsonPaths {
		seen[path] = true
	}
	for range count {
		path, e := r.Str()
		if e != nil {
			return e
		}
		if path == "" || seen[path] {
			return fmt.Errorf("clickhouse: duplicate or empty JSON path")
		}
		seen[path] = true
		child, e := newNativeColumn("", "Dynamic", c.context, c.depth+1)
		if e != nil {
			return e
		}
		c.jsonPaths = append(c.jsonPaths, path)
		c.children = append(c.children, child)
	}
	for _, child := range c.children {
		if e := child.state(r); e != nil {
			return e
		}
	}
	return nil
}
func (c *nativeColumn) decodeJSONColumn(r *proto.Reader, rows int) error {
	if c.jsonVersion == 1 {
		return c.jsonStrings.DecodeColumn(r, rows)
	}
	for _, child := range c.children {
		if e := child.decode(r, rows); e != nil {
			return e
		}
	}
	if c.jsonVersion == 0 {
		// The public leaf decoder unconditionally skips8*rows here and can leave
		// unread nonempty shared-data payloads. Reject that unsupported encoding
		// explicitly rather than publishing incomplete objects or misaligned rows.
		for range rows {
			count, e := r.UInt64()
			if e != nil {
				return e
			}
			if count != 0 {
				return fmt.Errorf("clickhouse: nonempty legacy JSON shared data requires a compatible codec")
			}
		}
	}
	return nil
}
func (c *nativeColumn) jsonRow(row int) any {
	if c.jsonVersion == 1 {
		return sqlutil.LossyUTF8([]byte(c.jsonStrings.Row(row)))
	}
	object := chcol.NewJSON()
	for i, path := range c.jsonPaths {
		value := c.children[i].row(row)
		if i >= c.jsonTyped && value == nil {
			continue
		}
		object.SetValueAtPath(path, value)
	}
	return object.NestedMap()
}
