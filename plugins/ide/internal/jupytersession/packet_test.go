package jupyter

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"reflect"
	"testing"
)

func TestSocketBridgeFramingKeepsOpaqueMultipartBytesAndPacketOrder(t *testing.T) {
	var pipe bytes.Buffer
	first := bridgePacket{Kind: "sent", ID: "msg"}
	second := bridgePacket{
		Kind: "message", Channel: IOPub, Frames: [][]byte{
			[]byte("topic"), []byte("<IDS|MSG>"), {0, 255, 0, 127},
		},
	}
	for _, packet := range []bridgePacket{first, second} {
		if err := writePacket(&pipe, packet); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []bridgePacket{first, second} {
		var packet bridgePacket
		if err := readPacket(&pipe, &packet); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(packet, want) {
			t.Fatalf("framed packet = %#v, want %#v", packet, want)
		}
	}
	if err := readPacket(&pipe, new(bridgePacket)); err != io.EOF {
		t.Fatalf("closed pipe returned %v", err)
	}
}

func TestPacketRejectsTruncatedAndConcatenatedValues(t *testing.T) {
	for name, payload := range map[string][]byte{
		"truncated":    []byte(`{"kind":"sent"`),
		"second-value": []byte(`{"kind":"sent"}{"kind":"opened"}`),
	} {
		t.Run(name, func(t *testing.T) {
			var size [4]byte
			binary.BigEndian.PutUint32(size[:], uint32(len(payload)))
			packet := append(size[:], payload...)
			if err := readPacket(bytes.NewReader(packet), new(json.RawMessage)); err == nil {
				t.Fatal("invalid bridge frame accepted")
			}
		})
	}
}
