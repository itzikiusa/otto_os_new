package clickhouse

import (
	"fmt"
	"sort"

	"github.com/ClickHouse/ch-go/proto"
)

// Dynamic uses the announced wire version, never a guessed server version.
// Each announced child is decoded by the same recursive native type tree, so
// dictionary/container maps never pass through the leaf client's Go map Row().
func (c *nativeColumn) dynamicState(r *proto.Reader) error {
	version, e := r.UInt64()
	if e != nil {
		return e
	}
	if version != 1 && version != 3 {
		return fmt.Errorf("clickhouse: unsupported Dynamic serialization version %d", version)
	}
	c.dynamicVersion = version
	if version == 1 {
		if _, e = r.UVarInt(); e != nil {
			return e
		}
	} // Legacy max_types.
	count, e := r.UVarInt()
	if e != nil {
		return e
	}
	if count > 100_000_000 {
		return fmt.Errorf("clickhouse: suspicious Dynamic type count")
	}
	names := make([]string, 0, int(count)+1)
	for range count {
		name, e := r.Str()
		if e != nil {
			return e
		}
		names = append(names, name)
	}
	if version == 1 {
		names = append(names, "SharedVariant")
		sort.Strings(names)
		discriminatorVersion, e := r.UInt64()
		if e != nil {
			return e
		}
		if discriminatorVersion != 0 {
			return fmt.Errorf("clickhouse: unsupported Dynamic Variant serialization version %d", discriminatorVersion)
		}
	}
	c.children = make([]*nativeColumn, 0, len(names))
	for _, name := range names {
		child, e := newNativeColumn("", name, c.context, c.depth+1)
		if e != nil {
			return e
		}
		c.children = append(c.children, child)
	}
	for _, child := range c.children {
		if e := child.state(r); e != nil {
			return e
		}
	}
	return nil
}
func (c *nativeColumn) decodeDynamic(r *proto.Reader, rows int) error {
	c.dynamicTags = make([]int, rows)
	c.variantOffsets = make([]int, rows)
	counts := make([]int, len(c.children))
	for i := range rows {
		var tag uint64
		var e error
		switch {
		case c.dynamicVersion == 1 || len(counts) <= 255:
			var v uint8
			v, e = r.UInt8()
			tag = uint64(v)
		case len(counts) <= 65535:
			var v uint16
			v, e = r.UInt16()
			tag = uint64(v)
		case uint64(len(counts)) <= 4294967295:
			var v uint32
			v, e = r.UInt32()
			tag = uint64(v)
		default:
			tag, e = r.UInt64()
		}
		if e != nil {
			return e
		}
		null := c.dynamicVersion == 1 && tag == 255 || c.dynamicVersion == 3 && tag == uint64(len(counts))
		if null {
			c.dynamicTags[i] = -1
			continue
		}
		if tag >= uint64(len(counts)) {
			return fmt.Errorf("clickhouse: invalid Dynamic discriminator %d", tag)
		}
		c.dynamicTags[i] = int(tag)
		c.variantOffsets[i] = counts[tag]
		counts[tag]++
	}
	for i, child := range c.children {
		if e := child.decode(r, counts[i]); e != nil {
			return e
		}
	}
	return nil
}
