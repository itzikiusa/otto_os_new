package clickhouse

import (
	"fmt"
	"github.com/ClickHouse/ch-go/proto"
	"strconv"
	"strings"
)

// NativeColumn is a typed, lossless physical column tree. Values is a direct
// ch-go vector for scalar leaves (Decimal coefficients and raw epoch ticks).
// Containers retain offsets, masks, tags and child columns. No Row() conversion
// is used when decoding, forwarding, or re-encoding this representation.
// Buffers are borrowed until the next NativeConsumer call, as NativeBlock states.
type NativeColumn struct {
	fileLimits               *NativeFileLimits
	Declared                 proto.ColumnType
	Values                   proto.Column
	Children                 []*NativeColumn
	Offsets                  proto.ColUInt64
	Nulls                    proto.ColUInt8
	Tags8                    proto.ColUInt8
	Tags16                   proto.ColUInt16
	Tags32                   proto.ColUInt32
	Tags64                   proto.ColUInt64
	DictionarySegments       []NativeDictionarySegment
	JSONPaths                []string
	DynamicTypes             []string
	StateVersion             uint64
	StateLimit               uint64
	kind                     string
	count, depth, typedPaths int
	implicitNull             bool
	globalDictionary         *NativeColumn
}

// NativeDictionarySegment retains the exact LC flags, dictionary updates and
// typed indexes. GlobalIncluded distinguishes a reused dictionary from a wire
// update; Global points to the active typed dictionary in either case.
type NativeDictionarySegment struct {
	Flags              uint64
	Global, Additional *NativeColumn
	GlobalIncluded     bool
	Keys               proto.Column
}

func NewNativeColumn(ty proto.ColumnType) (*NativeColumn, error) { return newBulkColumn(ty, 0) }
func newBulkColumn(ty proto.ColumnType, depth int) (*NativeColumn, error) {
	return newBulkColumnLimited(ty, depth, nil)
}
func newBulkColumnLimited(ty proto.ColumnType, depth int, limits *NativeFileLimits) (*NativeColumn, error) {
	if depth > 128 {
		return nil, fmt.Errorf("clickhouse: bulk type nesting exceeds128")
	}
	kind, args, e := typeParts(string(ty))
	if e != nil {
		return nil, e
	}
	if limits != nil {
		if _, e := countNativeFileLimit(limits, uint64(len(args))); e != nil {
			return nil, e
		}
	}
	c := &NativeColumn{Declared: ty, kind: kind, depth: depth, fileLimits: limits}
	child := func(t string) (*NativeColumn, error) {
		return newBulkColumnLimited(proto.ColumnType(t), depth+1, limits)
	}
	if kind == "SimpleAggregateFunction" {
		if len(args) < 2 {
			return nil, fmt.Errorf("clickhouse: invalid aggregate wrapper")
		}
		v, e := child(args[len(args)-1])
		if e != nil {
			return nil, e
		}
		v.Declared = ty
		return v, nil
	}
	physical := ""
	switch kind {
	case "Nested":
		physical = "Array(Tuple(" + strings.Join(args, ",") + "))"
	case "Point":
		physical = "Tuple(Float64,Float64)"
	case "Ring", "LineString":
		physical = "Array(Point)"
	case "Polygon", "MultiLineString":
		physical = "Array(Ring)"
	case "MultiPolygon":
		physical = "Array(Polygon)"
	}
	if physical != "" {
		v, e := child(physical)
		if e != nil {
			return nil, e
		}
		v.Declared = ty
		return v, nil
	}
	expected := -1
	switch kind {
	case "Array", "Nullable", "LowCardinality":
		expected = 1
	case "Map":
		expected = 2
	case "Tuple", "Variant":
		expected = len(args)
		if len(args) == 1 && args[0] == "" {
			args = nil
			expected = 0
		}
	}
	if expected >= 0 {
		if len(args) != expected {
			return nil, fmt.Errorf("clickhouse: malformed bulk %s", kind)
		}
		for _, arg := range args {
			if kind == "Tuple" {
				arg = tupleType(arg)
			}
			v, e := child(arg)
			if e != nil {
				return nil, e
			}
			c.Children = append(c.Children, v)
		}
		if kind == "LowCardinality" && c.Children[0].kind == "Nullable" {
			c.Children[0].implicitNull = true
		}
		return c, nil
	}
	if kind == "Dynamic" {
		return c, nil
	}
	if kind == "JSON" {
		for _, arg := range args {
			if strings.HasPrefix(arg, "max_dynamic_") || strings.HasPrefix(arg, "SKIP") {
				continue
			}
			t := tupleType(arg)
			if t == arg {
				return nil, fmt.Errorf("clickhouse: invalid bulk JSON typed path")
			}
			path := strings.Trim(strings.TrimSpace(strings.TrimSuffix(arg, t)), "`\"")
			v, e := child(t)
			if e != nil {
				return nil, e
			}
			c.JSONPaths = append(c.JSONPaths, path)
			c.Children = append(c.Children, v)
		}
		c.typedPaths = len(c.Children)
		return c, nil
	}
	switch kind {
	case "Bool", "Boolean":
		c.Values = new(proto.ColBool)
	case "Int8", "Enum8":
		c.Values = new(proto.ColInt8)
	case "Int16", "Enum16":
		c.Values = new(proto.ColInt16)
	case "Int32", "Time", "Time32":
		c.Values = new(proto.ColInt32)
	case "Int64", "DateTime64", "Time64":
		c.Values = new(proto.ColInt64)
	case "UInt8":
		c.Values = new(proto.ColUInt8)
	case "UInt16":
		c.Values = new(proto.ColUInt16)
	case "UInt32":
		c.Values = new(proto.ColUInt32)
	case "UInt64":
		c.Values = new(proto.ColUInt64)
	case "Int128":
		c.Values = new(proto.ColInt128)
	case "UInt128":
		c.Values = new(proto.ColUInt128)
	case "Int256":
		c.Values = new(proto.ColInt256)
	case "UInt256":
		c.Values = new(proto.ColUInt256)
	case "Float32":
		c.Values = new(proto.ColFloat32)
	case "Float64":
		c.Values = new(proto.ColFloat64)
	case "BFloat16":
		c.Values = new(proto.ColBFloat16)
	case "Date":
		c.Values = new(proto.ColDate)
	case "Date32":
		c.Values = new(proto.ColDate32)
	case "DateTime":
		c.Values = new(proto.ColDateTime)
	case "UUID":
		c.Values = new(proto.ColUUID)
	case "IPv4":
		c.Values = new(proto.ColIPv4)
	case "IPv6":
		c.Values = new(proto.ColIPv6)
	case "String", "SharedVariant":
		c.Values = new(proto.ColStr)
	case "Nothing":
		c.Values = new(proto.ColNothing)
	case "FixedString":
		if len(args) != 1 {
			return nil, fmt.Errorf("clickhouse: invalid FixedString")
		}
		n, e := strconv.Atoi(args[0])
		if e != nil || n <= 0 {
			return nil, fmt.Errorf("clickhouse: invalid FixedString size")
		}
		if limits != nil && n > limits.MaxAllocationBytes {
			return nil, fmt.Errorf("clickhouse: Native file FixedString allocation limit exceeded")
		}
		c.Values = &proto.ColFixedStr{Size: n}
	case "Decimal", "Decimal32", "Decimal64", "Decimal128", "Decimal256":
		p, s := 0, 0
		if kind == "Decimal" {
			if len(args) != 2 {
				return nil, fmt.Errorf("clickhouse: invalid Decimal")
			}
			p, e = strconv.Atoi(args[0])
			if e == nil {
				s, e = strconv.Atoi(args[1])
			}
		} else {
			p = map[string]int{"Decimal32": 9, "Decimal64": 18, "Decimal128": 38, "Decimal256": 76}[kind]
			if len(args) != 1 {
				return nil, fmt.Errorf("clickhouse: invalid decimal alias")
			}
			s, e = strconv.Atoi(args[0])
		}
		if e != nil || p < 1 || p > 76 || s < 0 || s > p {
			return nil, fmt.Errorf("clickhouse: invalid decimal precision/scale")
		}
		switch {
		case p <= 9:
			c.Values = new(proto.ColDecimal32)
		case p <= 18:
			c.Values = new(proto.ColDecimal64)
		case p <= 38:
			c.Values = new(proto.ColDecimal128)
		default:
			c.Values = new(proto.ColDecimal256)
		}
	case "QBit":
		element, n, e := proto.ParseQBitType(ty)
		if e != nil {
			return nil, e
		}
		v, e := proto.NewColQBit(element, n)
		if e != nil {
			return nil, e
		}
		c.Values = v
	default:
		if strings.HasPrefix(kind, "Interval") {
			c.Values = new(proto.ColInt64)
		} else {
			return nil, fmt.Errorf("clickhouse: unsupported native bulk type %q", ty)
		}
	}
	return c, nil
}
func (c *NativeColumn) Type() proto.ColumnType { return c.Declared }
func (c *NativeColumn) Rows() int {
	if c.Values != nil {
		return c.Values.Rows()
	}
	return c.count
}
func (c *NativeColumn) Reset() {
	c.count = 0
	c.Offsets.Reset()
	c.Nulls.Reset()
	c.Tags8.Reset()
	c.Tags16.Reset()
	c.Tags32.Reset()
	c.Tags64.Reset()
	c.DictionarySegments = c.DictionarySegments[:0]
	if c.Values != nil {
		c.Values.Reset()
	}
	for _, v := range c.Children {
		v.Reset()
	}
}
func (c *NativeColumn) WriteColumn(w *proto.Writer) { w.ChainBuffer(c.EncodeColumn) }
func (c *NativeColumn) EncodeState(b *proto.Buffer) {
	switch c.kind {
	case "LowCardinality":
		b.PutUInt64(c.StateVersion)
	case "Variant":
		b.PutUInt64(c.StateVersion)
	case "Dynamic":
		c.encodeDynamicState(b)
		return
	case "JSON":
		c.encodeJSONState(b)
		return
	}
	for _, v := range c.Children {
		v.EncodeState(b)
	}
}
func (c *NativeColumn) DecodeState(r *proto.Reader) error {
	switch c.kind {
	case "LowCardinality", "Variant":
		v, e := r.UInt64()
		if e != nil {
			return e
		}
		c.StateVersion = v
		want := uint64(0)
		if c.kind == "LowCardinality" {
			want = 1
		}
		if v != want {
			return fmt.Errorf("clickhouse: unsupported bulk %s state version %d", c.kind, v)
		}
	case "Dynamic":
		return c.decodeDynamicState(r)
	case "JSON":
		return c.decodeJSONState(r)
	}
	for _, v := range c.Children {
		if e := v.DecodeState(r); e != nil {
			return e
		}
	}
	return nil
}
func (c *NativeColumn) DecodeColumn(r *proto.Reader, rows int) error {
	if _, e := c.checkedCount(uint64(rows)); e != nil {
		return e
	}
	if c.fileLimits != nil {
		if fixed, ok := c.Values.(*proto.ColFixedStr); ok && rows > c.fileLimits.MaxAllocationBytes/fixed.Size {
			return fmt.Errorf("clickhouse: Native file FixedString allocation limit exceeded")
		}
	}
	c.count = rows
	if c.Values != nil {
		return c.Values.DecodeColumn(r, rows)
	}
	switch c.kind {
	case "Array", "Map":
		if e := c.Offsets.DecodeColumn(r, rows); e != nil {
			return e
		}
		n := uint64(0)
		for _, v := range c.Offsets {
			if v < n || v > uint64(int(^uint(0)>>1)) {
				return fmt.Errorf("clickhouse: invalid bulk offsets")
			}
			n = v
		}
		for _, v := range c.Children {
			if e := v.DecodeColumn(r, int(n)); e != nil {
				return e
			}
		}
	case "Nullable":
		if !c.implicitNull {
			if e := c.Nulls.DecodeColumn(r, rows); e != nil {
				return e
			}
		}
		return c.Children[0].DecodeColumn(r, rows)
	case "Tuple":
		for _, v := range c.Children {
			if e := v.DecodeColumn(r, rows); e != nil {
				return e
			}
		}
	case "LowCardinality":
		return c.decodeDictionary(r, rows)
	case "Variant", "Dynamic":
		return c.decodeTagged(r, rows)
	case "JSON":
		return c.decodeJSON(r, rows)
	default:
		return fmt.Errorf("clickhouse: unsupported bulk column %s", c.kind)
	}
	return nil
}
func (c *NativeColumn) EncodeColumn(b *proto.Buffer) {
	if c.Values != nil {
		c.Values.EncodeColumn(b)
		return
	}
	switch c.kind {
	case "Array", "Map":
		c.Offsets.EncodeColumn(b)
	case "Nullable":
		if !c.implicitNull {
			c.Nulls.EncodeColumn(b)
		}
	case "LowCardinality":
		c.encodeDictionary(b)
		return
	case "Variant", "Dynamic":
		c.encodeTags(b)
	case "JSON":
		c.encodeJSON(b)
		return
	}
	for _, v := range c.Children {
		v.EncodeColumn(b)
	}
}

type nativeBulkResult struct {
	fileLimits *NativeFileLimits
	columns    proto.Input
	rows       int
}

func newNativeBulkResult() *nativeBulkResult   { return &nativeBulkResult{} }
func (r *nativeBulkResult) Block() NativeBlock { return NativeBlock{Columns: r.columns, Rows: r.rows} }
func (r *nativeBulkResult) DecodeResult(reader *proto.Reader, version int, b proto.Block) error {
	if r.fileLimits != nil {
		if b.Columns < 0 || b.Rows < 0 || b.Columns > r.fileLimits.MaxColumns || b.Rows > r.fileLimits.MaxRowsPerBlock {
			return fmt.Errorf("clickhouse: Native file block column/row limit exceeded")
		}
		if _, e := countNativeFileLimit(r.fileLimits, uint64(b.Rows)); e != nil {
			return e
		}
		reader.SetAllocationLimit(r.fileLimits.MaxAllocationBytes)
	}
	if len(r.columns) > 0 && b.Columns != len(r.columns) {
		return fmt.Errorf("clickhouse: native bulk schema column count changed")
	}
	r.rows = b.Rows
	for i := 0; i < b.Columns; i++ {
		name, e := reader.Str()
		if e != nil {
			return e
		}
		ty, e := reader.Str()
		if e != nil {
			return e
		}
		if proto.FeatureCustomSerialization.In(version) {
			custom, e := reader.Bool()
			if e != nil {
				return e
			}
			if custom {
				return fmt.Errorf("clickhouse: custom bulk serialization unsupported")
			}
		}
		var c *NativeColumn
		if i == len(r.columns) {
			c, e = newBulkColumnLimited(proto.ColumnType(ty), 0, r.fileLimits)
			if e != nil {
				return e
			}
			r.columns = append(r.columns, proto.InputColumn{Name: name, Data: c})
		} else {
			entry := r.columns[i]
			if entry.Name != name || string(entry.Data.Type()) != ty {
				return fmt.Errorf("clickhouse: native bulk schema changed")
			}
			c = entry.Data.(*NativeColumn)
		}
		c.Reset()
		if b.Rows > 0 {
			if e = c.DecodeState(reader); e != nil {
				return e
			}
			if e = c.DecodeColumn(reader, b.Rows); e != nil {
				return e
			}
		}
	}
	return nil
}
