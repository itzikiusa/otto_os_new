package proxy

import (
	"bytes"
	"encoding/binary"
	"reflect"
	"testing"
)

func i16(b []byte, n int16) []byte  { return binary.BigEndian.AppendUint16(b, uint16(n)) }
func i32(b []byte, n int32) []byte  { return binary.BigEndian.AppendUint32(b, uint32(n)) }
func str(b []byte, s string) []byte { return append(i16(b, int16(len(s))), s...) }
func TestSourceParsesRequestHeader(t *testing.T) {
	b := str(i32(i16(i16(nil, 3), 9), 42), "rdkafka")
	h, ok := ParseRequestHeader(b)
	if !ok || h.APIKey != APIMetadata || h.APIVersion != 9 || h.CorrelationID != 42 {
		t.Fatal(h, ok)
	}
	if _, ok = ParseRequestHeader([]byte{0, 1, 2}); ok {
		t.Fatal("short header")
	}
}
func TestSourceFlexibleClassification(t *testing.T) {
	for _, v := range []struct {
		k, v int16
		want bool
	}{{APIMetadata, 8, false}, {APIMetadata, 9, true}, {APIFindCoordinator, 2, false}, {APIFindCoordinator, 3, true}, {APIVersions, 3, true}} {
		if IsFlexible(v.k, v.v) != v.want {
			t.Fatal(v)
		}
	}
}
func metadata() []byte {
	b := i32(i32(i32(nil, 7), 0), 2)
	b = i32(str(i32(b, 101), "b-1.msk.amazonaws.com"), 9094)
	b = str(b, "use1-az1")
	b = i32(str(i32(b, 102), "b-2.msk.amazonaws.com"), 9094)
	return append(i16(b, -1), []byte("TRAILING-TOPICS-BYTES")...)
}
func TestSourceMetadataEndpointsAndRewrite(t *testing.T) {
	b := metadata()
	ep, e := MetadataBrokerEndpoints(b, 4)
	if e != nil || !reflect.DeepEqual(ep, []Endpoint{{"b-1.msk.amazonaws.com", 9094}, {"b-2.msk.amazonaws.com", 9094}}) {
		t.Fatal(ep, e)
	}
	out, e := RewriteMetadata(b, 4, func(h string, p uint16) Endpoint {
		if p != 9094 {
			t.Fatal(p)
		}
		port := uint16(30002)
		if h == "b-1.msk.amazonaws.com" {
			port = 30001
		}
		return Endpoint{"127.0.0.1", port}
	})
	if e != nil {
		t.Fatal(e)
	}
	ep, e = MetadataBrokerEndpoints(out, 4)
	if e != nil || !reflect.DeepEqual(ep, []Endpoint{{"127.0.0.1", 30001}, {"127.0.0.1", 30002}}) || !bytes.HasSuffix(out, []byte("TRAILING-TOPICS-BYTES")) || binary.BigEndian.Uint32(out) != 7 {
		t.Fatal(ep, e)
	}
}
func TestSourceFindCoordinatorV1Rewrite(t *testing.T) {
	b := i32(i16(i16(i32(i32(nil, 9), 0), 0), -1), 5)
	b = i32(str(b, "b-3.msk.amazonaws.com"), 9094)
	ep, e := FindCoordinatorEndpoint(b, 1)
	if e != nil || ep == nil || *ep != (Endpoint{"b-3.msk.amazonaws.com", 9094}) {
		t.Fatal(ep, e)
	}
	out, e := RewriteFindCoordinator(b, 1, func(string, uint16) Endpoint { return Endpoint{"127.0.0.1", 40005} })
	if e != nil {
		t.Fatal(e)
	}
	ep, e = FindCoordinatorEndpoint(out, 1)
	if e != nil || ep == nil || *ep != (Endpoint{"127.0.0.1", 40005}) {
		t.Fatal(ep, e)
	}
}
func TestSourceFindCoordinatorErrorPassthrough(t *testing.T) {
	b := i32(str(i16(i32(i32(nil, 1), 0), 15), "not available"), -1)
	b = i32(str(b, ""), -1)
	ep, e := FindCoordinatorEndpoint(b, 1)
	if e != nil || ep != nil {
		t.Fatal(ep, e)
	}
	out, e := RewriteFindCoordinator(b, 1, func(string, uint16) Endpoint { t.Fatal("empty host resolver called"); return Endpoint{} })
	if e != nil || !bytes.Equal(out, b) {
		t.Fatal(out, e)
	}
}
func TestSourceClampAPIVersionsFlexible(t *testing.T) {
	b := append(i16(i32(nil, 3), 0), 4)
	for _, v := range [][3]int16{{0, 0, 9}, {APIMetadata, 0, 12}, {APIFindCoordinator, 0, 4}} {
		b = append(i16(i16(i16(b, v[0]), v[1]), v[2]), 0)
	}
	b = append(i32(b, 0), 0)
	ClampAPIVersions(b, true)
	maxes := []int16{}
	for _, p := range []int{11, 18, 25} {
		maxes = append(maxes, int16(binary.BigEndian.Uint16(b[p:p+2])))
	}
	if !reflect.DeepEqual(maxes, []int16{9, 8, 2}) {
		t.Fatal(maxes)
	}
}
func TestSourceClampAPIVersionsClassic(t *testing.T) {
	b := i16(i16(i16(i32(i16(i32(nil, 3), 0), 1), APIMetadata), 0), 11)
	b = i32(b, 0)
	ClampAPIVersions(b, false)
	if binary.BigEndian.Uint16(b[14:16]) != 8 {
		t.Fatal(b)
	}
}
func TestProtocolMalformedAndSourcePartialClamp(t *testing.T) {
	b := i16(i16(i16(i32(i16(i32(nil, 3), 0), 2), APIMetadata), 0), 11)
	ClampAPIVersions(b, false)
	if binary.BigEndian.Uint16(b[14:16]) != 8 {
		t.Fatal("source preserves complete earlier patches")
	}
	for n := 0; n < 12; n++ {
		if _, e := MetadataBrokerEndpoints(metadata()[:n], 4); e == nil {
			t.Fatal(n)
		}
	}
}
