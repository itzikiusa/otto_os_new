package clickhouse

import (
	"bytes"
	"fmt"
	"github.com/ClickHouse/ch-go/proto"
)

func (c *NativeColumn) emptyDictionary() (*NativeColumn, error) {
	child, e := newBulkColumn(c.Children[0].Declared, c.depth+1)
	if e != nil {
		return nil, e
	}
	child.implicitNull = c.Children[0].implicitNull
	var state proto.Buffer
	c.Children[0].EncodeState(&state)
	if e = child.DecodeState(proto.NewReader(bytes.NewReader(state.Buf))); e != nil {
		return nil, e
	}
	return child, nil
}
func (c *NativeColumn) readDictionary(r *proto.Reader) (*NativeColumn, error) {
	count, e := r.UInt64()
	if e != nil {
		return nil, e
	}
	n, e := bulkCount(count)
	if e != nil {
		return nil, e
	}
	child, e := c.emptyDictionary()
	if e != nil {
		return nil, e
	}
	if e = child.DecodeColumn(r, n); e != nil {
		return nil, e
	}
	return child, nil
}
func (c *NativeColumn) decodeDictionary(r *proto.Reader, rows int) error {
	read := 0
	for read < rows {
		flags, e := r.UInt64()
		if e != nil {
			return e
		}
		if flags&255 > 3 || flags&^uint64(0x7ff) != 0 {
			return fmt.Errorf("clickhouse: unsupported bulk LC flags %x", flags)
		}
		seg := NativeDictionarySegment{Flags: flags}
		global, additional, update := flags&256 != 0, flags&512 != 0, flags&1024 != 0
		if !global && !additional {
			return fmt.Errorf("clickhouse: LC segment has no dictionary")
		}
		if global && (c.globalDictionary == nil || update) {
			c.globalDictionary, e = c.readDictionary(r)
			if e != nil {
				return e
			}
			seg.GlobalIncluded = true
		}
		if global {
			seg.Global = c.globalDictionary
		}
		if additional {
			seg.Additional, e = c.readDictionary(r)
			if e != nil {
				return e
			}
		}
		pending, e := r.UInt64()
		if e != nil {
			return e
		}
		n, e := bulkCount(pending)
		if e != nil {
			return e
		}
		if n == 0 || n > rows-read {
			return fmt.Errorf("clickhouse: bulk LC segment row count mismatch")
		}
		switch flags & 255 {
		case 0:
			seg.Keys = new(proto.ColUInt8)
		case 1:
			seg.Keys = new(proto.ColUInt16)
		case 2:
			seg.Keys = new(proto.ColUInt32)
		case 3:
			seg.Keys = new(proto.ColUInt64)
		}
		if e = seg.Keys.DecodeColumn(r, n); e != nil {
			return e
		}
		limit := 0
		if seg.Global != nil {
			limit += seg.Global.Rows()
		}
		if seg.Additional != nil {
			limit += seg.Additional.Rows()
		}
		check := func(v uint64) error {
			if v >= uint64(limit) {
				return fmt.Errorf("clickhouse: LC dictionary index out of range")
			}
			return nil
		}
		switch keys := seg.Keys.(type) {
		case *proto.ColUInt8:
			for _, v := range *keys {
				if e = check(uint64(v)); e != nil {
					return e
				}
			}
		case *proto.ColUInt16:
			for _, v := range *keys {
				if e = check(uint64(v)); e != nil {
					return e
				}
			}
		case *proto.ColUInt32:
			for _, v := range *keys {
				if e = check(uint64(v)); e != nil {
					return e
				}
			}
		case *proto.ColUInt64:
			for _, v := range *keys {
				if e = check(v); e != nil {
					return e
				}
			}
		}
		c.DictionarySegments = append(c.DictionarySegments, seg)
		read += n
	}
	return nil
}
func (c *NativeColumn) encodeDictionary(b *proto.Buffer) {
	for _, s := range c.DictionarySegments {
		b.PutUInt64(s.Flags)
		if s.GlobalIncluded {
			b.PutUInt64(uint64(s.Global.Rows()))
			s.Global.EncodeColumn(b)
		}
		if s.Additional != nil {
			b.PutUInt64(uint64(s.Additional.Rows()))
			s.Additional.EncodeColumn(b)
		}
		b.PutUInt64(uint64(s.Keys.Rows()))
		s.Keys.EncodeColumn(b)
	}
}
