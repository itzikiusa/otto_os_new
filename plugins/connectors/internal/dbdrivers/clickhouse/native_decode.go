package clickhouse

import (
	"bytes"
	"fmt"
	"github.com/shopspring/decimal"
	"math"
	"math/big"
	"net"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/sqlutil"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/ClickHouse/ch-go/proto"
	"github.com/ClickHouse/clickhouse-go/v2/lib/chcol"
	"github.com/ClickHouse/clickhouse-go/v2/lib/column"
)

// nativeResult consumes public ch-go blocks without converting a Map into a Go
// map. Container nodes retain their own offsets and recurse to wire children;
// official clickhouse-go column decoders handle native scalar representations.
type nativeResult struct {
	Columns  []model.Column
	columns  []*nativeColumn
	location *time.Location
}

func newNativeResult(location *time.Location) *nativeResult {
	if location == nil {
		location = time.UTC
	}
	return &nativeResult{Columns: []model.Column{}, location: location}
}
func (r *nativeResult) DecodeResult(reader *proto.Reader, version int, block proto.Block) error {
	if len(r.columns) > 0 && len(r.columns) != block.Columns {
		return fmt.Errorf("clickhouse: result column count changed")
	}
	for i := 0; i < block.Columns; i++ {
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
				return fmt.Errorf("clickhouse: custom column serialization is unsupported")
			}
		}
		if i >= len(r.columns) {
			c, e := newNativeColumn(name, ty, &column.ServerContext{Revision: uint64(version), Timezone: r.location}, 0)
			if e != nil {
				return e
			}
			r.columns = append(r.columns, c)
			hint := ty
			r.Columns = append(r.Columns, model.Column{Name: name, TypeHint: &hint})
		} else if r.Columns[i].Name != name || r.columns[i].ty != ty {
			return fmt.Errorf("clickhouse: result column name/type changed")
		}
		c := r.columns[i]
		c.reset()
		if block.Rows > 0 {
			if e := c.state(reader); e != nil {
				return e
			}
			if e := c.decode(reader, block.Rows); e != nil {
				return fmt.Errorf("clickhouse: decode %s: %w", name, e)
			}
		}
	}
	return nil
}
func (r *nativeResult) Row(index int) []any {
	row := make([]any, len(r.columns))
	for i, c := range r.columns {
		row[i] = c.row(index)
	}
	return row
}

type nativeColumn struct {
	jsonVersion    uint64
	jsonPaths      []string
	jsonTyped      int
	jsonStrings    proto.ColStr
	dynamicVersion uint64
	dynamicTags    []int
	context        *column.ServerContext
	depth          int
	kind, ty       string
	leaf           column.Interface
	children       []*nativeColumn
	offsets        proto.ColUInt64
	nulls          proto.ColUInt8
	rows           int
	keys           []uint64
	lowDictionary  bool
	enum8          proto.ColInt8
	enum16         proto.ColInt16
	enumLabels     map[int64]string
	lowValues      []any
	variantTags    proto.ColUInt8
	variantOffsets []int
	date64         proto.ColInt64
	precision      int
	dateLocation   *time.Location
}

func typeParts(ty string) (string, []string, error) {
	start := strings.IndexByte(ty, '(')
	if start < 0 {
		return ty, nil, nil
	}
	if !strings.HasSuffix(ty, ")") {
		return "", nil, fmt.Errorf("clickhouse: malformed native type %q", ty)
	}
	body := ty[start+1 : len(ty)-1]
	parts := []string{}
	begin, depth := 0, 0
	var quote byte
	escaped := false
	for i := 0; i < len(body); i++ {
		c := body[i]
		if escaped {
			escaped = false
			continue
		}
		if quote != 0 {
			if c == '\\' {
				escaped = true
			} else if c == quote {
				if i+1 < len(body) && body[i+1] == quote {
					i++
					continue
				}
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"', '`':
			quote = c
		case '(':
			depth++
		case ')':
			depth--
			if depth < 0 {
				return "", nil, fmt.Errorf("clickhouse: malformed native type")
			}
		case ',':
			if depth == 0 {
				parts = append(parts, strings.TrimSpace(body[begin:i]))
				begin = i + 1
			}
		}
	}
	if quote != 0 || depth != 0 {
		return "", nil, fmt.Errorf("clickhouse: malformed native type")
	}
	parts = append(parts, strings.TrimSpace(body[begin:]))
	return strings.TrimSpace(ty[:start]), parts, nil
}
func tupleType(arg string) string {
	// Named tuple fields have one identifier followed by the actual type. This
	// scanner is type syntax only; it never classifies or rewrites SQL statements.
	var quote byte
	escaped := false
	for i := 0; i < len(arg); i++ {
		c := arg[i]
		if escaped {
			escaped = false
			continue
		}
		if quote != 0 {
			if c == '\\' {
				escaped = true
			} else if c == quote {
				quote = 0
			}
			continue
		}
		if i == 0 && (c == '`' || c == '"') {
			quote = c
			continue
		}
		if c == '(' {
			return arg
		}
		if c == ' ' || c == '\t' {
			return strings.TrimSpace(arg[i:])
		}
	}
	return arg
}
func newNativeColumn(name, ty string, sc *column.ServerContext, depth int) (*nativeColumn, error) {
	if depth > 128 {
		return nil, fmt.Errorf("clickhouse: native type nesting exceeds128")
	}
	kind, args, e := typeParts(ty)
	if e != nil {
		return nil, e
	}
	// Transparent physical encodings still retain the declared outer wire type.
	// Recurse through our container decoder, which preserves ordered duplicate
	// maps and normalizes every nested scalar instead of exposing leaf Go values.
	if kind == "SimpleAggregateFunction" && len(args) >= 2 {
		child, e := newNativeColumn(name, args[len(args)-1], sc, depth+1)
		if e != nil {
			return nil, e
		}
		child.ty = ty
		return child, nil
	}
	if kind == "Nested" {
		child, e := newNativeColumn(name, "Array(Tuple("+strings.Join(args, ",")+"))", sc, depth+1)
		if e != nil {
			return nil, e
		}
		child.ty = ty
		return child, nil
	}
	c := &nativeColumn{kind: kind, ty: ty, context: sc, depth: depth}
	if kind == "Dynamic" {
		return c, nil
	}
	if kind == "JSON" {
		for _, arg := range args {
			if strings.HasPrefix(arg, "max_dynamic_") || strings.HasPrefix(arg, "SKIP") {
				continue
			}
			childType := tupleType(arg)
			if childType == arg {
				return nil, fmt.Errorf("clickhouse: invalid typed JSON path")
			}
			path := strings.Trim(strings.TrimSpace(strings.TrimSuffix(arg, childType)), "`\"")
			child, e := newNativeColumn("", childType, sc, depth+1)
			if e != nil {
				return nil, e
			}
			c.jsonPaths = append(c.jsonPaths, path)
			c.children = append(c.children, child)
		}
		c.jsonTyped = len(c.children)
		return c, nil
	}
	if kind == "DateTime64" {
		if len(args) < 1 || len(args) > 2 {
			return nil, fmt.Errorf("clickhouse: invalid DateTime64 type")
		}
		precision, e := strconv.Atoi(args[0])
		if e != nil || precision < 0 || precision > 9 {
			return nil, fmt.Errorf("clickhouse: invalid DateTime64 precision")
		}
		c.precision = precision
		c.dateLocation = sc.Timezone
		if c.dateLocation == nil {
			c.dateLocation = time.UTC
		}
		if len(args) == 2 {
			zone := strings.TrimSpace(args[1])
			if len(zone) < 2 || zone[0] != '\'' || zone[len(zone)-1] != '\'' {
				return nil, fmt.Errorf("clickhouse: invalid DateTime64 timezone")
			}
			c.dateLocation, e = time.LoadLocation(zone[1 : len(zone)-1])
			if e != nil {
				return nil, e
			}
		}
		return c, nil
	}

	expected := 0
	switch kind {
	case "Array", "Nullable", "LowCardinality":
		expected = 1
	case "Map":
		expected = 2
	case "Tuple", "Variant":
		expected = len(args)
	}
	if expected > 0 {
		if len(args) != expected {
			return nil, fmt.Errorf("clickhouse: malformed %s type", kind)
		}
		for _, arg := range args {
			if kind == "Tuple" {
				arg = tupleType(arg)
			}
			child, e := newNativeColumn(name, arg, sc, depth+1)
			if e != nil {
				return nil, e
			}
			if kind == "LowCardinality" && child.kind == "Nullable" {
				child.lowDictionary = true
			}
			c.children = append(c.children, child)
		}
		return c, nil
	}
	leafType := ty
	// Public scalar codecs accept canonical Decimal(P,S), while native peers can
	// send the equivalent explicit physical-width alias. Keep wire metadata intact.
	precisions := map[string]int{"Decimal32": 9, "Decimal64": 18, "Decimal128": 38, "Decimal256": 76}
	if precision, ok := precisions[kind]; ok {
		if len(args) != 1 {
			return nil, fmt.Errorf("clickhouse: malformed decimal alias")
		}
		scale, e := strconv.Atoi(args[0])
		if e != nil || scale < 0 || scale > precision {
			return nil, fmt.Errorf("clickhouse: invalid decimal alias scale")
		}
		leafType = fmt.Sprintf("Decimal(%d,%d)", precision, scale)
	}
	leaf, e := column.Type(leafType).Column(name, sc)
	if e != nil {
		return nil, e
	}
	if kind == "Enum8" || kind == "Enum16" {
		c.enumLabels = map[int64]string{}
		var previous int64
		for _, arg := range args {
			entry := arg
			offset := strings.LastIndex(arg, "=")
			var number int64
			var parsed bool
			if offset >= 0 {
				number, e = strconv.ParseInt(strings.TrimSpace(arg[offset+1:]), 10, 64)
				parsed = e == nil
			}
			if !parsed {
				number = previous + 1
				entry = arg + " = " + strconv.FormatInt(number, 10)
			}
			previous = number
			single, e := column.Type(kind+"("+entry+")").Column(name, sc)
			if e != nil {
				return nil, e
			}
			var encoded proto.Buffer
			if kind == "Enum8" {
				encoded.PutInt8(int8(number))
			} else {
				encoded.PutInt16(int16(number))
			}
			if e = single.Decode(proto.NewReader(bytes.NewReader(encoded.Buf)), 1); e != nil {
				return nil, e
			}
			if _, exists := c.enumLabels[number]; !exists {
				c.enumLabels[number], _ = single.Row(0, false).(string)
			}
		}
	} else {
		c.leaf = leaf
	}
	return c, nil
}
func (c *nativeColumn) reset() {
	c.keys = c.keys[:0]
	c.lowValues = c.lowValues[:0]
	c.rows = 0
	c.offsets.Reset()
	c.nulls.Reset()
	c.enum8.Reset()
	c.enum16.Reset()
	c.date64.Reset()
	c.jsonStrings.Reset()
	c.variantTags.Reset()
	c.dynamicTags = c.dynamicTags[:0]
	c.variantOffsets = c.variantOffsets[:0]
	if c.leaf != nil {
		c.leaf.Reset()
	}
	for _, child := range c.children {
		child.reset()
	}
}
func (c *nativeColumn) state(reader *proto.Reader) error {
	if c.kind == "JSON" {
		return c.jsonState(reader)
	}
	if c.kind == "Dynamic" {
		return c.dynamicState(reader)
	}

	if c.kind == "Variant" {
		version, e := reader.UInt64()
		if e != nil {
			return e
		}
		if version != 0 {
			return fmt.Errorf("clickhouse: unsupported Variant serialization version %d", version)
		}
	}

	if c.kind == "LowCardinality" {
		version, e := reader.UInt64()
		if e != nil {
			return e
		}
		if version != 1 {
			return fmt.Errorf("clickhouse: unsupported LowCardinality state version %d", version)
		}
	}
	if c.leaf != nil {
		if custom, ok := c.leaf.(column.CustomSerialization); ok {
			return custom.ReadStatePrefix(reader)
		}
		return nil
	}
	for _, child := range c.children {
		if e := child.state(reader); e != nil {
			return e
		}
	}
	return nil
}
func (c *nativeColumn) decode(reader *proto.Reader, rows int) error {
	c.rows = rows
	if c.leaf != nil {
		return c.leaf.Decode(reader, rows)
	}
	switch c.kind {
	case "JSON":
		return c.decodeJSONColumn(reader, rows)
	case "Dynamic":
		return c.decodeDynamic(reader, rows)
	case "Variant":
		if e := c.variantTags.DecodeColumn(reader, rows); e != nil {
			return e
		}
		counts := make([]int, len(c.children))
		c.variantOffsets = make([]int, rows)
		for i, tag := range c.variantTags {
			if tag == 255 {
				continue
			}
			if int(tag) >= len(counts) {
				return fmt.Errorf("clickhouse: invalid Variant discriminator %d", tag)
			}
			c.variantOffsets[i] = counts[tag]
			counts[tag]++
		}
		for i, child := range c.children {
			if e := child.decode(reader, counts[i]); e != nil {
				return e
			}
		}
		return nil
	case "DateTime64":
		return c.date64.DecodeColumn(reader, rows)
	case "Enum8":
		return c.enum8.DecodeColumn(reader, rows)
	case "Enum16":
		return c.enum16.DecodeColumn(reader, rows)
	case "Array", "Map":
		if e := c.offsets.DecodeColumn(reader, rows); e != nil {
			return e
		}
		var previous uint64
		for _, offset := range c.offsets {
			if offset < previous || offset > 100_000_000 {
				return fmt.Errorf("clickhouse: invalid/suspicious native container offset")
			}
			previous = offset
		}
		for _, child := range c.children {
			if e := child.decode(reader, int(previous)); e != nil {
				return e
			}
		}
	case "LowCardinality":
		return c.decodeLowCardinality(reader, rows)
	case "Nullable":
		if c.lowDictionary {
			return c.children[0].decode(reader, rows)
		}
		if e := c.nulls.DecodeColumn(reader, rows); e != nil {
			return e
		}
		return c.children[0].decode(reader, rows)
	case "Tuple":
		for _, child := range c.children {
			if e := child.decode(reader, rows); e != nil {
				return e
			}
		}
	default:
		return fmt.Errorf("clickhouse: unknown native container %s", c.kind)
	}
	return nil
}
func (c *nativeColumn) row(i int) any {
	if c.kind == "JSON" {
		return c.jsonRow(i)
	}
	if c.kind == "Dynamic" {
		tag := c.dynamicTags[i]
		if tag < 0 {
			return nil
		}
		return c.children[tag].row(c.variantOffsets[i])
	}

	if c.kind == "Variant" {
		tag := c.variantTags[i]
		if tag == 255 {
			return nil
		}
		return c.children[tag].row(c.variantOffsets[i])
	}

	if c.kind == "DateTime64" {
		scale := int64(1)
		for range c.precision {
			scale *= 10
		}
		ticks := int64(c.date64[i])
		// Divide first; multiplying seconds into nanoseconds overflows for valid
		// server DateTime64 dates beyond2262 (and for negative dates).
		sec, frac := ticks/scale, ticks%scale
		if frac < 0 {
			sec--
			frac += scale
		}
		date := time.Unix(sec, frac*(int64(time.Second)/scale)).In(c.dateLocation)
		text := date.Format("2006-01-02 15:04:05")
		if c.precision > 0 {
			text += "." + fmt.Sprintf("%09d", date.Nanosecond())[:c.precision]
		}
		return text
	}

	if c.kind == "Enum8" || c.kind == "Enum16" {
		var backing int64
		if c.kind == "Enum8" {
			backing = int64(c.enum8[i])
		} else {
			backing = int64(c.enum16[i])
		}
		if label, exists := c.enumLabels[backing]; exists {
			return label
		}
		return backing
	}
	if c.leaf != nil {
		return nativeScalar(c.leaf.Row(i, false), c.ty)
	}
	switch c.kind {
	case "LowCardinality":
		if i >= len(c.lowValues) {
			return nil
		}
		return c.lowValues[i]
	case "Nullable":
		if c.lowDictionary {
			if i == 0 {
				return nil
			}
			return c.children[0].row(i)
		}
		if c.nulls[i] != 0 {
			return nil
		}
		return c.children[0].row(i)
	case "Tuple":
		values := make([]any, len(c.children))
		for k, child := range c.children {
			values[k] = child.row(i)
		}
		return values
	case "Array", "Map":
		start := uint64(0)
		if i > 0 {
			start = c.offsets[i-1]
		}
		end := c.offsets[i]
		values := make([]any, 0, int(end-start))
		for j := start; j < end; j++ {
			v := c.children[0].row(int(j))
			if c.kind == "Map" {
				v = []any{v, c.children[1].row(int(j))}
			}
			values = append(values, v)
		}
		return values
	}
	return nil
}
func nativeScalar(value any, ty string) any {
	if value == nil {
		return nil
	}
	kind, args, _ := typeParts(ty)
	if kind == "SimpleAggregateFunction" && len(args) >= 2 {
		return nativeScalar(value, args[len(args)-1])
	}
	if object, ok := value.(*chcol.JSON); ok {
		if object == nil {
			return nil
		}
		types := map[string]string{}
		for _, arg := range args {
			field, fieldType, found := strings.Cut(strings.TrimSpace(arg), " ")
			if found && !strings.HasPrefix(arg, "SKIP") {
				types[strings.Trim(field, "`")] = strings.TrimSpace(fieldType)
			}
		}
		normalized := chcol.NewJSON()
		for path, v := range object.ValuesByPath() {
			normalized.SetValueAtPath(path, nativeScalar(v, types[path]))
		}
		return normalized.NestedMap()
	}
	if variant, ok := value.(chcol.Variant); ok {
		return nativeScalar(variant.Any(), variant.Type())
	}
	if duration, ok := value.(time.Duration); ok && (kind == "Time" || kind == "Time64") {
		precision := 0
		if kind == "Time64" {
			precision = 3
			if len(args) > 0 {
				precision, _ = strconv.Atoi(args[0])
			}
		}
		// Magnitude arithmetic avoids overflowing on the minimum signed duration.
		negative := duration < 0
		n := uint64(duration)
		if negative {
			n = uint64(-(duration + 1)) + 1
		}
		seconds := n / uint64(time.Second)
		text := fmt.Sprintf("%02d:%02d:%02d", seconds/3600, (seconds/60)%60, seconds%60)
		if precision > 0 {
			text += "." + fmt.Sprintf("%09d", n%uint64(time.Second))[:min(precision, 9)]
		}
		if negative {
			text = "-" + text
		}
		return text
	}
	if (kind == "LowCardinality" || kind == "Nullable") && len(args) == 1 {
		return nativeScalar(value, args[0])
	}
	switch number := value.(type) {
	case big.Int:
		text := number.String()
		if kind == "Int256" || kind == "UInt256" {
			text += "::" + kind
		}
		return text
	case *big.Int:
		if number == nil {
			return nil
		}
		return nativeScalar(*number, ty)
	case decimal.Decimal:
		scale := 0
		if kind == "Decimal" && len(args) == 2 {
			scale, _ = strconv.Atoi(args[1])
		} else if len(args) > 0 {
			scale, _ = strconv.Atoi(args[0])
		}
		// Explicitly approved correctness deviation from the frozen source's
		// Display bug (missing leading zeros/scale0 dot) and Decimal256 panic.
		// Fixed-point formatting retains declared scale using integer arithmetic.
		return number.StringFixed(int32(scale))
	}

	v := reflect.ValueOf(value)
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return nil
		}
		return nativeScalar(v.Elem().Interface(), ty)
	}
	if kind == "Array" && len(args) == 1 && (v.Kind() == reflect.Slice || v.Kind() == reflect.Array) {
		values := make([]any, v.Len())
		for i := range values {
			values[i] = nativeScalar(v.Index(i).Interface(), args[0])
		}
		return values
	}
	if kind == "Tuple" {
		values := make([]any, len(args))
		for i, arg := range args {
			childType := tupleType(arg)
			if v.Kind() == reflect.Map {
				name := strings.Trim(strings.TrimSpace(strings.TrimSuffix(arg, childType)), "`\"")
				child := v.MapIndex(reflect.ValueOf(name))
				if child.IsValid() {
					values[i] = nativeScalar(child.Interface(), childType)
				}
			} else if (v.Kind() == reflect.Array || v.Kind() == reflect.Slice) && i < v.Len() {
				values[i] = nativeScalar(v.Index(i).Interface(), childType)
			}
		}
		return values
	}
	if kind == "Point" || kind == "Ring" || kind == "Polygon" || kind == "MultiPolygon" {
		return nativeGeo(v, kind)
	}
	if date, ok := value.(time.Time); ok {
		switch kind {
		case "Date", "Date32":
			return date.Format("2006-01-02")
		case "DateTime":
			return date.Format("2006-01-02 15:04:05")
		case "DateTime64":
			precision := 0
			if len(args) > 0 {
				precision, _ = strconv.Atoi(args[0])
			}
			text := date.Format("2006-01-02 15:04:05")
			if precision > 0 {
				text += "." + fmt.Sprintf("%09d", date.Nanosecond())[:min(precision, 9)]
			}
			return text
		}
	}
	if ip, ok := value.(net.IP); ok {
		return ip.String()
	}
	switch v.Kind() {
	case reflect.Int64:
		if kind == "Int64" {
			return strconv.FormatInt(v.Int(), 10)
		}
		return v.Int()
	case reflect.Uint64:
		if kind == "UInt64" {
			return strconv.FormatUint(v.Uint(), 10)
		}
		return v.Uint()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32:
		return v.Int()
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32:
		return v.Uint()
	case reflect.Float32, reflect.Float64:
		n := v.Float()
		if math.IsNaN(n) {
			return "NaN"
		}
		if math.IsInf(n, 1) {
			return "inf"
		}
		if math.IsInf(n, -1) {
			return "-inf"
		}
		return n
	case reflect.String:
		return sqlutil.LossyUTF8([]byte(v.String()))
	case reflect.Bool:
		return v.Bool()
	}
	if b, ok := value.([]byte); ok {
		return sqlutil.LossyUTF8(b)
	}
	if text, ok := value.(fmt.Stringer); ok {
		return text.String()
	}
	return value
}

// LowCardinality's dictionary retains native child columns; converting that
// dictionary to generic Go map values would already have lost duplicate keys.
// decodeLowCardinality follows pinned klickhouse's per-block segmented
// dictionaries. Materialize each dictionary before another segment overwrites
// its wire children, preserving nested ordered maps and global/additional modes.
func (c *nativeColumn) decodeLowCardinality(reader *proto.Reader, rows int) error {
	child := c.children[0]
	nullable := child.kind == "Nullable"
	if nullable {
		child = child.children[0]
	}
	readDictionary := func() ([]any, error) {
		count, e := reader.UInt64()
		if e != nil {
			return nil, e
		}
		if count > 100_000_000 {
			return nil, fmt.Errorf("clickhouse: suspicious LowCardinality dictionary size")
		}
		child.reset()
		if e = child.decode(reader, int(count)); e != nil {
			return nil, e
		}
		values := make([]any, int(count))
		for i := range values {
			values[i] = child.row(i)
		}
		return values, nil
	}
	var global, additional []any
	for len(c.lowValues) < rows {
		flags, e := reader.UInt64()
		if e != nil {
			return e
		}
		keyType := flags & 0xff
		if keyType > 3 {
			return fmt.Errorf("clickhouse: invalid LowCardinality key type")
		}
		needsGlobal, hasAdditional, update := flags&(1<<8) != 0, flags&(1<<9) != 0, flags&(1<<10) != 0
		if needsGlobal && (global == nil || update) {
			global, e = readDictionary()
			if e != nil {
				return e
			}
		}
		if hasAdditional {
			additional, e = readDictionary()
			if e != nil {
				return e
			}
		}
		pending, e := reader.UInt64()
		if e != nil {
			return e
		}
		reading := min(pending, uint64(rows-len(c.lowValues)))
		for i := uint64(0); i < reading; i++ {
			var index uint64
			switch keyType {
			case 0:
				var n uint8
				n, e = reader.UInt8()
				index = uint64(n)
			case 1:
				var n uint16
				n, e = reader.UInt16()
				index = uint64(n)
			case 2:
				var n uint32
				n, e = reader.UInt32()
				index = uint64(n)
			case 3:
				index, e = reader.UInt64()
			}
			if e != nil {
				return e
			}
			var value any
			if hasAdditional && !needsGlobal {
				if nullable && index == 0 {
					value = nil
				} else if index < uint64(len(additional)) {
					value = additional[index]
				} else {
					return fmt.Errorf("clickhouse: LowCardinality dictionary index out of range")
				}
			} else if needsGlobal && !hasAdditional {
				if index >= uint64(len(global)) {
					return fmt.Errorf("clickhouse: LowCardinality dictionary index out of range")
				}
				value = global[index]
			} else if needsGlobal && hasAdditional {
				if nullable && index == 0 {
					value = nil
				} else if index < uint64(len(additional)) {
					value = additional[index]
				} else {
					index -= uint64(len(additional))
					if index >= uint64(len(global)) {
						return fmt.Errorf("clickhouse: LowCardinality dictionary index out of range")
					}
					value = global[index]
				}
			}
			c.lowValues = append(c.lowValues, value)
		}
	}
	return nil
}

// Geo values use pinned klickhouse's derived Rust Debug newtype representation.
// Rust core fmt/float.rs general-debug uses exponential below1e-4 or at1e16;
// decimal Debug retains at least one fractional digit.
func rustDebugFloat(n float64) string {
	if math.IsNaN(n) {
		return "NaN"
	}
	if math.IsInf(n, 1) {
		return "inf"
	}
	if math.IsInf(n, -1) {
		return "-inf"
	}
	absolute := math.Abs(n)
	if absolute != 0 && absolute < 1e-4 || absolute >= 1e16 {
		text := strconv.FormatFloat(n, 'e', -1, 64)
		parts := strings.SplitN(text, "e", 2)
		exponent, _ := strconv.Atoi(parts[1])
		return parts[0] + "e" + strconv.Itoa(exponent)
	}
	text := strconv.FormatFloat(n, 'f', -1, 64)
	if !strings.Contains(text, ".") {
		text += ".0"
	}
	return text
}
func nativeGeo(value reflect.Value, kind string) string {
	parts := make([]string, value.Len())
	if kind == "Point" {
		for i := range parts {
			parts[i] = rustDebugFloat(value.Index(i).Float())
		}
	} else {
		child := map[string]string{"Ring": "Point", "Polygon": "Ring", "MultiPolygon": "Polygon"}[kind]
		for i := range parts {
			parts[i] = nativeGeo(value.Index(i), child)
		}
	}
	return kind + "([" + strings.Join(parts, ", ") + "])"
}
