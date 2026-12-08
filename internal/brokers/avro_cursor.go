package brokers

import (
	"encoding/binary"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"github.com/hamba/avro/v2"
	"math"
	"math/big"
	"otto/internal/orderedjson"
	"strconv"
	"strings"
	"unicode/utf8"
)

const avroMaxAllocation uint64 = 512 * 1024 * 1024

// Exact root-built arm64 monomorphizations, retained in avro-allocation-layout.json.
const (
	avroSourceValueBytes    uint64 = 56
	avroSourceMapEntryBytes uint64 = 80
)

var errAvroVarintEOF = errors.New("Failed to read bytes for decoding variable length integer: failed to fill whole buffer")
var errAvroOverflow = errors.New("Overflow when decoding integer value")

type avroCursor struct {
	body   []byte
	pos    int
	reader *avro.Reader
}

func newAvroCursor(body []byte) *avroCursor {
	return &avroCursor{body: body, reader: avro.NewReader(nil, 0)}
}

// Frame one at-most-ten-byte number, then use the public Hamba numeric reader.
// Its unbuffered EOF/overflow framing differs from Apache's: never read byte11.
func (c *avroCursor) long() (int64, error) {
	start := c.pos
	for n := 0; n < 10; n++ {
		if c.pos == len(c.body) {
			return 0, errAvroVarintEOF
		}
		b := c.body[c.pos]
		c.pos++
		if b&128 == 0 {
			c.reader.Reset(c.body[start:c.pos])
			c.reader.Error = nil
			v := c.reader.ReadLong()
			if c.reader.Error != nil {
				return 0, errAvroOverflow
			}
			return v, nil
		}
	}
	return 0, errAvroOverflow
}
func (c *avroCursor) int32() (int32, error) {
	v, e := c.long()
	if e != nil {
		return 0, e
	}
	if v < math.MinInt32 || v > math.MaxInt32 {
		return 0, fmt.Errorf("Decoded integer out of range for i32: %d: out of range integral type conversion attempted", v)
	}
	return int32(v), nil
}
func allocation(desired uint64) error {
	return fmt.Errorf("Unable to allocate %d bytes (maximum allowed: %d). Change the limit using `apache_avro::util::max_allocation_bytes`", desired, avroMaxAllocation)
}
func (c *avroCursor) length() (uint64, error) {
	n, e := c.long()
	if e != nil {
		return 0, e
	}
	if n < 0 {
		return 0, fmt.Errorf("Cannot convert i64 to usize: %d", n)
	}
	if uint64(n) > avroMaxAllocation {
		return 0, allocation(uint64(n))
	}
	return uint64(n), nil
}
func (c *avroCursor) sequenceLength() (uint64, error) {
	n, e := c.long()
	if e != nil {
		return 0, e
	}
	if n < 0 {
		if _, e = c.long(); e != nil {
			return 0, e
		}
		if n == math.MinInt64 {
			return 0, errAvroOverflow
		}
		n = -n
	}
	if uint64(n) > avroMaxAllocation {
		return 0, allocation(uint64(n))
	}
	return uint64(n), nil
}
func collectionGuard(previous, count, size uint64) error {
	if count > math.MaxUint64-previous {
		return errAvroOverflow
	}
	n := count + previous
	if n > math.MaxUint64/size {
		return errAvroOverflow
	}
	desired := n * size
	if desired > avroMaxAllocation {
		return allocation(desired)
	}
	return nil
}
func (c *avroCursor) take(n uint64) ([]byte, bool) {
	if n > uint64(len(c.body)-c.pos) {
		c.pos = len(c.body)
		return nil, false
	}
	b := c.body[c.pos : c.pos+int(n)]
	c.pos += int(n)
	return b, true
}
func (c *avroCursor) bytes() ([]byte, error) {
	n, e := c.length()
	if e != nil {
		return nil, e
	}
	b, ok := c.take(n)
	if !ok {
		return nil, errors.New("Failed to read bytes: failed to fill whole buffer")
	}
	return b, nil
}
func (c *avroCursor) string() (any, error) {
	n, e := c.length()
	if e != nil {
		return nil, e
	}
	b, ok := c.take(n)
	if !ok {
		return nil, nil
	}
	if !utf8.Valid(b) {
		return nil, errors.New("Invalid utf-8 string")
	}
	return string(b), nil
}
func (s *ParsedAvroSchema) read(c *avroCursor, schema avro.Schema) (any, error) {
	if ref, ok := schema.(*avro.RefSchema); ok {
		return s.read(c, ref.Schema())
	}
	logical := s.logical[schema]
	switch schema.Type() {
	case avro.Null:
		return nil, nil
	case avro.Boolean:
		b, ok := c.take(1)
		if !ok {
			return nil, nil
		}
		switch b[0] {
		case 0:
			return false, nil
		case 1:
			return true, nil
		}
		return nil, fmt.Errorf("Invalid u8 for bool: %d", b[0])
	case avro.Int:
		v, e := c.int32()
		return v, e
	case avro.Long:
		v, e := c.long()
		if e != nil {
			return nil, e
		}
		switch logical {
		case "timestamp-nanos":
			return avroNanosValue{Value: v}, nil
		case "local-timestamp-nanos":
			return avroNanosValue{Value: v, Local: true}, nil
		}
		return v, nil
	case avro.Float:
		b, ok := c.take(4)
		if !ok {
			return nil, errors.New("Failed to read float: failed to fill whole buffer")
		}
		return math.Float32frombits(binary.LittleEndian.Uint32(b)), nil
	case avro.Double:
		b, ok := c.take(8)
		if !ok {
			return nil, errors.New("Failed to read double: failed to fill whole buffer")
		}
		return math.Float64frombits(binary.LittleEndian.Uint64(b)), nil
	case avro.String:
		v, e := c.string()
		if e != nil {
			return nil, e
		}
		if logical == "uuid" {
			if v == nil {
				return nil, errors.New("Failed to read bytes: unexpected end of file")
			}
			text := v.(string)
			e := uuid.Validate(text)
			u := uuid.Nil
			if e == nil {
				u, e = uuid.Parse(text)
			}
			if e != nil {
				return nil, fmt.Errorf("Failed to convert &str to UUID: %s", sourceUUIDError(text))
			}
			return u.String(), nil
		}
		return v, nil
	case avro.Bytes:
		b, e := c.bytes()
		if e != nil {
			return nil, e
		}
		return avroBytesProjection(b, logical)
	case avro.Fixed:
		n := schema.(*avro.FixedSchema).Size()
		b, ok := c.take(uint64(n))
		if !ok {
			if logical == "duration" {
				return nil, errors.New("Failed to read duration: failed to fill whole buffer")
			}
			return nil, fmt.Errorf("Failed to read fixed number of bytes '%d': : failed to fill whole buffer", n)
		}
		if logical == "uuid" && n != 16 {
			return nil, fmt.Errorf("Failed to convert Fixed bytes to UUID. It must be exactly 16 bytes, got %d", n)
		}
		if logical == "duration" {
			return avroDurationValue{binary.LittleEndian.Uint32(b), binary.LittleEndian.Uint32(b[4:]), binary.LittleEndian.Uint32(b[8:])}, nil
		}
		return avroBytesProjection(b, logical)
	case avro.Enum:
		v, e := c.int32()
		if e != nil {
			return nil, e
		}
		if v < 0 {
			return nil, fmt.Errorf("Cannot convert i32 to usize: %d", v)
		}
		symbols := schema.(*avro.EnumSchema).Symbols()
		if s.emptyEnums[schema] {
			symbols = nil
		}
		if int64(v) >= int64(len(symbols)) {
			return nil, fmt.Errorf("Enum value index %d is out of bounds %d", v, len(symbols))
		}
		return symbols[v], nil
	case avro.Union:
		index, e := c.long()
		if e != nil {
			if errors.Is(e, errAvroVarintEOF) {
				return nil, nil
			}
			return nil, e
		}
		if index < 0 {
			return nil, fmt.Errorf("Cannot convert i64 to usize: %d", index)
		}
		types := schema.(*avro.UnionSchema).Types()
		if uint64(index) >= uint64(len(types)) {
			return nil, fmt.Errorf("Union index %d out of bounds: %d", index, len(types))
		}
		return s.read(c, types[index])
	case avro.Record:
		record := orderedjson.New()
		for _, field := range schema.(*avro.RecordSchema).Fields() {
			v, e := s.read(c, field.Type())
			if e != nil {
				return nil, e
			}
			record.Set(field.Name(), v)
		}
		return record, nil
	case avro.Array:
		out := make([]any, 0)
		for {
			n, e := c.sequenceLength()
			if e != nil {
				return nil, e
			}
			if n == 0 {
				return out, nil
			}
			if e = collectionGuard(uint64(len(out)), n, avroSourceValueBytes); e != nil {
				return nil, e
			}
			for j := uint64(0); j < n; j++ {
				v, e := s.read(c, schema.(*avro.ArraySchema).Items())
				if e != nil {
					return nil, e
				}
				out = append(out, v)
			}
		}
	case avro.Map:
		out := orderedjson.New()
		for {
			n, e := c.sequenceLength()
			if e != nil {
				return nil, e
			}
			if n == 0 {
				return out, nil
			}
			if e = collectionGuard(uint64(out.Len()), n, avroSourceMapEntryBytes); e != nil {
				return nil, e
			}
			for j := uint64(0); j < n; j++ {
				k, e := c.string()
				if e != nil {
					return nil, e
				}
				key, ok := k.(string)
				if !ok {
					return nil, errors.New("Map key is not a string; key type is Null")
				}
				v, e := s.read(c, schema.(*avro.MapSchema).Values())
				if e != nil {
					return nil, e
				}
				out.Set(key, v)
			}
		}
	}
	return nil, fmt.Errorf("unsupported Avro schema type %s", schema.Type())
}
func signedBigEndian(b []byte) *big.Int {
	v := new(big.Int).SetBytes(b)
	if len(b) > 0 && b[0]&128 != 0 {
		v.Sub(v, new(big.Int).Lsh(big.NewInt(1), uint(8*len(b))))
	}
	return v
}
func decimalDebug(b []byte) string {
	return fmt.Sprintf("Decimal(Decimal { value: %s, len: %d })", signedBigEndian(b), len(b))
}
func bigDecimalDebug(coefficient *big.Int, scale int64) string {
	sign := "NoSign"
	if coefficient.Sign() > 0 {
		sign = "Plus"
	} else if coefficient.Sign() < 0 {
		sign = "Minus"
	}
	abs := new(big.Int).Abs(coefficient)
	words := []string{}
	mask := new(big.Int).SetUint64(math.MaxUint64)
	for abs.Sign() != 0 {
		limb := new(big.Int).And(abs, mask).Uint64()
		words = append(words, strconv.FormatUint(limb, 10))
		abs.Rsh(abs, 64)
	}
	return fmt.Sprintf("BigDecimal(BigDecimal(sign=%s, scale=%d, digits=[%s]))", sign, scale, strings.Join(words, ", "))
}
func durationDebug(months, days, millis uint32) string {
	return fmt.Sprintf("Duration(Duration { months: Months(%d), days: Days(%d), millis: Millis(%d) })", months, days, millis)
}
func avroBytesProjection(b []byte, logical string) (any, error) {
	switch logical {
	case "decimal":
		return avroDecimalValue(b), nil
	case "big-decimal":
		c := newAvroCursor(b)
		n, e := c.length()
		if e != nil {
			return nil, fmt.Errorf("Unreadable length for big decimal inner bytes: %v", e)
		}
		raw, ok := c.take(n)
		if !ok {
			return nil, errors.New("Failed to read double: failed to fill whole buffer")
		}
		scale, e := c.long()
		if e != nil {
			return nil, errors.New("Unreadable big decimal scale")
		}
		return avroBigDecimalValue{Coefficient: signedBigEndian(raw), Scale: scale}, nil
	case "uuid":
		u, e := uuid.FromBytes(b)
		if e != nil {
			return nil, fmt.Errorf("Failed to convert Fixed bytes to UUID: invalid length: expected 16 bytes, found %d", len(b))
		}
		return u.String(), nil
	}
	return b, nil
}
