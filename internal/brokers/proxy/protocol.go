// Package proxy contains the pure Kafka address-rewriting protocol used by the
// SSH proxy. Network listeners and SSH lifecycle belong to its runtime layer.
package proxy

import (
	"encoding/binary"
	"otto/internal/core"
	"unicode/utf8"
)

const (
	APIMetadata        int16 = 3
	APIFindCoordinator int16 = 10
	APIVersions        int16 = 18
	MetadataMax        int16 = 8
	FindCoordinatorMax int16 = 2
)

type ReqHeader struct {
	APIKey, APIVersion int16
	CorrelationID      int32
}
type Endpoint struct {
	Host string
	Port uint16
}

func ParseRequestHeader(b []byte) (ReqHeader, bool) {
	if len(b) < 8 {
		return ReqHeader{}, false
	}
	return ReqHeader{int16(binary.BigEndian.Uint16(b)), int16(binary.BigEndian.Uint16(b[2:])), int32(binary.BigEndian.Uint32(b[4:]))}, true
}
func IsFlexible(key, version int16) bool {
	switch key {
	case APIMetadata:
		return version >= 9
	case APIFindCoordinator, APIVersions:
		return version >= 3
	}
	return false
}
func upstream(s string) error { return core.Error{Kind: core.Upstream, Detail: "kafka: " + s} }

type reader struct {
	b []byte
	p int
	e error
}

func (r *reader) take(n int) []byte {
	if r.e != nil {
		return nil
	}
	if n < 0 || n > len(r.b)-r.p {
		r.e = upstream("truncated frame")
		return nil
	}
	v := r.b[r.p : r.p+n]
	r.p += n
	return v
}
func (r *reader) i16() int16 {
	v := r.take(2)
	if v == nil {
		return 0
	}
	return int16(binary.BigEndian.Uint16(v))
}
func (r *reader) i32() int32 {
	v := r.take(4)
	if v == nil {
		return 0
	}
	return int32(binary.BigEndian.Uint32(v))
}
func (r *reader) str() string {
	n := r.i16()
	if r.e != nil {
		return ""
	}
	if n < 0 {
		r.e = upstream("unexpected null string")
		return ""
	}
	b := r.take(int(n))
	if r.e == nil && !utf8.Valid(b) {
		r.e = upstream("invalid utf8")
	}
	return string(b)
}
func (r *reader) uvarint() uint64 {
	var v uint64
	var shift uint
	for {
		b := r.take(1)
		if b == nil {
			return 0
		}
		v |= uint64(b[0]&127) << shift
		if b[0]&128 == 0 {
			return v
		}
		shift += 7
		if shift >= 64 {
			r.e = upstream("varint overflow")
			return 0
		}
	}
}
func put16(b []byte, n int16) []byte      { return binary.BigEndian.AppendUint16(b, uint16(n)) }
func put32(b []byte, n int32) []byte      { return binary.BigEndian.AppendUint32(b, uint32(n)) }
func putString(b []byte, s string) []byte { return append(put16(b, int16(len(s))), s...) }

// ClampAPIVersions preserves source partial patches: complete entries preceding
// a malformed entry are still clamped; malformed per-entry tags are ignored.
func ClampAPIVersions(b []byte, flexible bool) {
	r := reader{b: b}
	r.take(4)
	r.i16()
	if r.e != nil {
		return
	}
	var count int64
	if flexible {
		n := r.uvarint()
		if n > 0 {
			n--
		}
		count = int64(n)
	} else {
		count = int64(r.i32())
	}
	if r.e != nil {
		return
	}
	type patch struct {
		off   int
		value int16
	}
	var patches []patch
	for i := int64(0); i < count; i++ {
		key := r.i16()
		if r.e != nil {
			break
		}
		r.i16()
		if r.e != nil {
			break
		}
		off := r.p
		max := r.i16()
		if r.e != nil {
			break
		}
		if flexible {
			r.uvarint()
			r.e = nil
		}
		var cap int16
		switch key {
		case APIMetadata:
			cap = MetadataMax
		case APIFindCoordinator:
			cap = FindCoordinatorMax
		default:
			continue
		}
		if max > cap {
			patches = append(patches, patch{off, cap})
		}
	}
	for _, p := range patches {
		binary.BigEndian.PutUint16(b[p.off:p.off+2], uint16(p.value))
	}
}
func (r *reader) nullable(out []byte, copyValue bool) []byte {
	n := r.i16()
	if copyValue {
		out = put16(out, n)
	}
	if n >= 0 {
		b := r.take(int(n))
		if copyValue {
			out = append(out, b...)
		}
	}
	return out
}
func MetadataBrokerEndpoints(b []byte, version int16) ([]Endpoint, error) {
	r := reader{b: b}
	r.take(4)
	if version >= 3 {
		r.take(4)
	}
	count := r.i32()
	out := make([]Endpoint, 0)
	for i := int32(0); i < count && r.e == nil; i++ {
		r.i32()
		host := r.str()
		port := uint16(r.i32())
		if version >= 1 {
			r.nullable(nil, false)
		}
		out = append(out, Endpoint{host, port})
	}
	if r.e != nil {
		return nil, r.e
	}
	return out, nil
}
func RewriteMetadata(b []byte, version int16, resolve func(string, uint16) Endpoint) ([]byte, error) {
	r := reader{b: b}
	out := append([]byte{}, r.take(4)...)
	if version >= 3 {
		out = append(out, r.take(4)...)
	}
	count := r.i32()
	out = put32(out, count)
	for i := int32(0); i < count && r.e == nil; i++ {
		out = put32(out, r.i32())
		host := r.str()
		port := uint16(r.i32())
		if r.e != nil {
			break
		}
		v := resolve(host, port)
		out = put32(putString(out, v.Host), int32(v.Port))
		if version >= 1 {
			out = r.nullable(out, true)
		}
	}
	if r.e != nil {
		return nil, r.e
	}
	return append(out, b[r.p:]...), nil
}
func FindCoordinatorEndpoint(b []byte, version int16) (*Endpoint, error) {
	r := reader{b: b}
	r.take(4)
	if version >= 1 {
		r.take(4)
	}
	r.i16()
	if version >= 1 {
		r.nullable(nil, false)
	}
	r.i32()
	host := r.str()
	port := uint16(r.i32())
	if r.e != nil {
		return nil, r.e
	}
	if host == "" {
		return nil, nil
	}
	return &Endpoint{host, port}, nil
}
func RewriteFindCoordinator(b []byte, version int16, resolve func(string, uint16) Endpoint) ([]byte, error) {
	r := reader{b: b}
	out := append([]byte{}, r.take(4)...)
	if version >= 1 {
		out = append(out, r.take(4)...)
	}
	out = put16(out, r.i16())
	if version >= 1 {
		out = r.nullable(out, true)
	}
	out = put32(out, r.i32())
	host := r.str()
	port := r.i32()
	if r.e != nil {
		return nil, r.e
	}
	if host != "" {
		v := resolve(host, uint16(port))
		host = v.Host
		port = int32(v.Port)
	}
	out = put32(putString(out, host), port)
	return append(out, b[r.p:]...), nil
}
