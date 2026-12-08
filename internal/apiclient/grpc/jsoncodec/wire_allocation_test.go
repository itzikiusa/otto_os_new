package jsoncodec

import (
	"os"
	"runtime"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// Opt-in, single-operation allocation probe. It exercises no network or native
// provider and constructs the large input once, outside the measured region.
func TestWirePreflightAllocationMeasurement(t *testing.T) {
	if os.Getenv("OTTO_GRPC_WIRE_ALLOCATION") != "1" {
		t.Skip("opt-in bounded allocation measurement")
	}
	desc, resolver := compileTestMessage(t, `syntax="proto3";package allocation;
message Message { bytes data=1; Message child=2; }`, "allocation.Message")
	const size, depth = 4 << 20, 100
	lengths := make([]int, depth+1)
	lengths[depth] = protowire.SizeTag(1) + protowire.SizeBytes(size)
	for i := depth - 1; i >= 0; i-- {
		lengths[i] = protowire.SizeTag(2) + protowire.SizeBytes(lengths[i+1])
	}
	raw := make([]byte, 0, lengths[0])
	for i := 0; i < depth; i++ {
		raw = protowire.AppendTag(raw, 2, protowire.BytesType)
		raw = protowire.AppendVarint(raw, uint64(lengths[i+1]))
	}
	raw = protowire.AppendTag(raw, 1, protowire.BytesType)
	raw = protowire.AppendVarint(raw, size)
	raw = append(raw, make([]byte, size)...)
	raw[len(raw)-1] = 123
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	m, err := DecodeWire(desc, raw, resolver)
	elapsed := time.Since(start)
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatal(err)
	}
	leaf := m.ProtoReflect()
	for i := 0; i < depth; i++ {
		leaf = leaf.Get(desc.Fields().ByNumber(2)).Message()
	}
	data := leaf.Get(desc.Fields().ByNumber(1)).Bytes()
	if len(data) != size || data[len(data)-1] != 123 {
		t.Fatal("decoded payload changed")
	}
	t.Logf("wire_allocation payload_bytes=%d depth=%d wire_bytes=%d total_alloc_bytes=%d mallocs=%d heap_alloc_before=%d heap_alloc_after=%d elapsed_ns=%d", size, depth, len(raw), after.TotalAlloc-before.TotalAlloc, after.Mallocs-before.Mallocs, before.HeapAlloc, after.HeapAlloc, elapsed.Nanoseconds())
	runtime.KeepAlive(m)
	runtime.KeepAlive(raw)
}

func TestWirePreflightAllocationBound(t *testing.T) {
	desc, resolver := compileTestMessage(t, `syntax="proto3";package allocation;
message Message { bytes data=1; Message child=2; map<string,int32> values=3; }`, "allocation.Message")
	const size, depth = 4 << 20, 100
	for _, dirty := range []bool{false, true} {
		name := "canonical"
		if dirty {
			name = "deep-noncanonical-map"
		}
		t.Run(name, func(t *testing.T) {
			var suffix []byte
			if dirty {
				// The actual source controls accept a Map tagged Varint. A
				// deliberately overlong tag proves normalization keeps its width.
				suffix = []byte{0x98, 0x00, 5, 10, 1, 'x', 16, 7}
			}
			lengths := make([]int, depth+1)
			lengths[depth] = protowire.SizeTag(1) + protowire.SizeBytes(size) + len(suffix)
			for i := depth - 1; i >= 0; i-- {
				lengths[i] = protowire.SizeTag(2) + protowire.SizeBytes(lengths[i+1])
			}
			raw := make([]byte, 0, lengths[0])
			for i := 0; i < depth; i++ {
				raw = protowire.AppendTag(raw, 2, protowire.BytesType)
				raw = protowire.AppendVarint(raw, uint64(lengths[i+1]))
			}
			raw = protowire.AppendTag(raw, 1, protowire.BytesType)
			raw = protowire.AppendVarint(raw, size)
			raw = append(raw, make([]byte, size)...)
			raw[len(raw)-1] = 123
			raw = append(raw, suffix...)
			runtime.GC()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			m, err := DecodeWire(desc, raw, resolver)
			runtime.ReadMemStats(&after)
			if err != nil {
				t.Fatal(err)
			}
			leaf := m.ProtoReflect()
			for i := 0; i < depth; i++ {
				leaf = leaf.Get(desc.Fields().ByNumber(2)).Message()
			}
			data := leaf.Get(desc.Fields().ByNumber(1)).Bytes()
			if len(data) != size || data[size-1] != 123 {
				t.Fatal("payload changed")
			}
			if dirty && leaf.Get(desc.Fields().ByNumber(3)).Map().Get(protoreflect.ValueOfString("x").MapKey()).Int() != 7 {
				t.Fatal("map lost")
			}
			if dirty && raw[len(raw)-len(suffix)] != 0x98 {
				t.Fatal("caller-owned input mutated")
			}
			allocated := after.TotalAlloc - before.TotalAlloc
			t.Logf("allocated_bytes=%d payload_bytes=%d depth=%d", allocated, size, depth)
			// Includes official dynamicpb's owned payload and descriptors; the
			// generous ceiling rejects the observed ~849MB nested rebuilding.
			if allocated > 6*size {
				t.Fatalf("preflight allocated %d bytes, ceiling %d", allocated, 6*size)
			}
			runtime.KeepAlive(m)
			runtime.KeepAlive(raw)
		})
	}
}
