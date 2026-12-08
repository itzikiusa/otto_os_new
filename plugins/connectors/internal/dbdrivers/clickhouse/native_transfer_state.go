package clickhouse

import (
	"fmt"
	"github.com/ClickHouse/ch-go/proto"
	"sort"
)

func bulkCount(v uint64) (int, error) {
	if v > uint64(int(^uint(0)>>1)) {
		return 0, fmt.Errorf("clickhouse: native bulk count overflows platform")
	}
	return int(v), nil
}
func (c *NativeColumn) decodeDynamicState(r *proto.Reader) error {
	v, e := r.UInt64()
	if e != nil {
		return e
	}
	if v != 1 && v != 3 {
		return fmt.Errorf("clickhouse: unsupported bulk Dynamic version %d", v)
	}
	c.StateVersion = v
	if v == 1 {
		c.StateLimit, e = r.UVarInt()
		if e != nil {
			return e
		}
	}
	count, e := r.UVarInt()
	if e != nil {
		return e
	}
	n, e := bulkCount(count)
	if e != nil {
		return e
	}
	c.DynamicTypes = make([]string, n)
	for i := range c.DynamicTypes {
		c.DynamicTypes[i], e = r.Str()
		if e != nil {
			return e
		}
	}
	names := append([]string{}, c.DynamicTypes...)
	if v == 1 {
		names = append(names, "SharedVariant")
		sort.Strings(names)
		variant, e := r.UInt64()
		if e != nil {
			return e
		}
		if variant != 0 {
			return fmt.Errorf("clickhouse: unsupported legacy Dynamic variant version")
		}
	}
	c.Children = nil
	for _, name := range names {
		child, e := newBulkColumn(proto.ColumnType(name), c.depth+1)
		if e != nil {
			return e
		}
		c.Children = append(c.Children, child)
	}
	for _, child := range c.Children {
		if e = child.DecodeState(r); e != nil {
			return e
		}
	}
	return nil
}
func (c *NativeColumn) encodeDynamicState(b *proto.Buffer) {
	b.PutUInt64(c.StateVersion)
	if c.StateVersion == 1 {
		b.PutUVarInt(c.StateLimit)
	}
	b.PutUVarInt(uint64(len(c.DynamicTypes)))
	for _, v := range c.DynamicTypes {
		b.PutString(v)
	}
	if c.StateVersion == 1 {
		b.PutUInt64(0)
	}
	for _, child := range c.Children {
		child.EncodeState(b)
	}
}
func (c *NativeColumn) tagWidth() int {
	if c.kind == "Variant" || c.StateVersion == 1 || len(c.Children) <= 255 {
		return 1
	}
	if len(c.Children) <= 65535 {
		return 2
	}
	if uint64(len(c.Children)) <= 4294967295 {
		return 4
	}
	return 8
}
func (c *NativeColumn) decodeTagged(r *proto.Reader, rows int) error {
	width := c.tagWidth()
	var e error
	switch width {
	case 1:
		e = c.Tags8.DecodeColumn(r, rows)
	case 2:
		e = c.Tags16.DecodeColumn(r, rows)
	case 4:
		e = c.Tags32.DecodeColumn(r, rows)
	case 8:
		e = c.Tags64.DecodeColumn(r, rows)
	}
	if e != nil {
		return e
	}
	counts := make([]int, len(c.Children))
	nullTag := uint64(len(counts))
	if c.kind == "Variant" || c.StateVersion == 1 {
		nullTag = 255
	}
	count := func(v uint64) error {
		if v == nullTag {
			return nil
		}
		if v >= uint64(len(counts)) {
			return fmt.Errorf("clickhouse: native bulk discriminator out of range")
		}
		counts[v]++
		return nil
	}
	switch width {
	case 1:
		for _, v := range c.Tags8 {
			if e = count(uint64(v)); e != nil {
				return e
			}
		}
	case 2:
		for _, v := range c.Tags16 {
			if e = count(uint64(v)); e != nil {
				return e
			}
		}
	case 4:
		for _, v := range c.Tags32 {
			if e = count(uint64(v)); e != nil {
				return e
			}
		}
	case 8:
		for _, v := range c.Tags64 {
			if e = count(v); e != nil {
				return e
			}
		}
	}
	for i, child := range c.Children {
		if e = child.DecodeColumn(r, counts[i]); e != nil {
			return e
		}
	}
	return nil
}
func (c *NativeColumn) encodeTags(b *proto.Buffer) {
	switch c.tagWidth() {
	case 1:
		c.Tags8.EncodeColumn(b)
	case 2:
		c.Tags16.EncodeColumn(b)
	case 4:
		c.Tags32.EncodeColumn(b)
	case 8:
		c.Tags64.EncodeColumn(b)
	}
}
func (c *NativeColumn) decodeJSONState(r *proto.Reader) error {
	v, e := r.UInt64()
	if e != nil {
		return e
	}
	c.StateVersion = v
	if v == 1 {
		c.Values = new(proto.ColStr)
		return nil
	}
	if v != 0 && v != 3 {
		return fmt.Errorf("clickhouse: unsupported bulk JSON version %d", v)
	}
	c.Values = nil
	if v == 0 {
		c.StateLimit, e = r.UVarInt()
		if e != nil {
			return e
		}
	}
	count, e := r.UVarInt()
	if e != nil {
		return e
	}
	n, e := bulkCount(count)
	if e != nil {
		return e
	}
	c.Children = c.Children[:c.typedPaths]
	c.JSONPaths = c.JSONPaths[:c.typedPaths]
	for range n {
		path, e := r.Str()
		if e != nil {
			return e
		}
		child, e := newBulkColumn("Dynamic", c.depth+1)
		if e != nil {
			return e
		}
		c.JSONPaths = append(c.JSONPaths, path)
		c.Children = append(c.Children, child)
	}
	for _, child := range c.Children {
		if e = child.DecodeState(r); e != nil {
			return e
		}
	}
	return nil
}
func (c *NativeColumn) encodeJSONState(b *proto.Buffer) {
	b.PutUInt64(c.StateVersion)
	if c.StateVersion == 1 {
		return
	}
	if c.StateVersion == 0 {
		b.PutUVarInt(c.StateLimit)
	}
	b.PutUVarInt(uint64(len(c.JSONPaths) - c.typedPaths))
	for _, path := range c.JSONPaths[c.typedPaths:] {
		b.PutString(path)
	}
	for _, child := range c.Children {
		child.EncodeState(b)
	}
}
func (c *NativeColumn) decodeJSON(r *proto.Reader, rows int) error {
	for _, child := range c.Children {
		if e := child.DecodeColumn(r, rows); e != nil {
			return e
		}
	}
	if c.StateVersion == 0 {
		if e := c.Offsets.DecodeColumn(r, rows); e != nil {
			return e
		}
		for _, v := range c.Offsets {
			if v != 0 {
				return fmt.Errorf("clickhouse: nonempty legacy JSON shared data bulk codec unsupported")
			}
		}
	}
	return nil
}
func (c *NativeColumn) encodeJSON(b *proto.Buffer) {
	for _, child := range c.Children {
		child.EncodeColumn(b)
	}
	if c.StateVersion == 0 {
		c.Offsets.EncodeColumn(b)
	}
}
