package pty

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"strings"
	"testing"
)

func TestHolderFrozenFrameCodecAndLimits(t *testing.T) {
	for _, kind := range []byte{frameHello, frameHelloAck, frameSnapshot, frameOutput, frameExited, frameSuperseded, frameInput, frameInputAck, frameResize, frameHistoryCap, frameRelease, frameKill, 0x55} {
		encoded := encodeFrame(kind, []byte("hello"))
		if len(encoded) != 10 || encoded[0] != kind || binary.BigEndian.Uint32(encoded[1:5]) != 5 {
			t.Fatal(encoded)
		}
		got, payload, err := readFrame(bytes.NewReader(encoded))
		if err != nil || got != kind || string(payload) != "hello" {
			t.Fatal(got, string(payload), err)
		}
	}
	oversized := []byte{frameOutput, 0, 0, 0, 0}
	binary.BigEndian.PutUint32(oversized[1:], maxHolderFrame+1)
	if _, _, err := readFrame(bytes.NewReader(oversized)); err == nil || err.Error() != "pty holder frame too large" {
		t.Fatal(err)
	}
	for n := 0; n < 10; n++ {
		if _, _, err := readFrame(bytes.NewReader(encodeFrame(frameOutput, []byte("hello"))[:n])); err == nil {
			t.Fatal("truncated frame accepted", n)
		}
	}
	grid := encodeGrid(120, 40)
	if !bytes.Equal(grid, []byte{0, 120, 0, 40}) {
		t.Fatal(grid)
	}
	cols, rows, rest, ok := parseGrid(append(grid, 9))
	if !ok || cols != 120 || rows != 40 || !bytes.Equal(rest, []byte{9}) {
		t.Fatal(cols, rows, rest, ok)
	}
	for n := 0; n < 4; n++ {
		if _, _, _, ok := parseGrid(grid[:n]); ok {
			t.Fatal("truncated grid accepted")
		}
	}
}

func TestHolderWireCommandAndInfoFollowSourceSerde(t *testing.T) {
	for _, raw := range []string{
		`{"program":"/bin/sh","args":[],"env":[]}`,
		`["/bin/sh",[],null,[]]`,
		`{"program":"/bin/sh","args":["-c","printf test"],"cwd":null,"env":[["TERM",""],["TERM","explicit"]],"future":true}`,
	} {
		var spec CommandSpec
		if err := json.Unmarshal([]byte(raw), &spec); err != nil {
			t.Fatal(raw, err)
		}
	}
	for _, raw := range []string{
		`{}`, `{"program":"x","args":null,"env":[]}`, `{"program":"x","args":[],"env":null}`,
		`{"program":"x","args":[],"env":[["a"]]}`, `{"program":"x","args":[],"env":[["a","b","c"]]}`,
		`{"program":"x","args":[],"env":[],"program":"y"}`, `{"program":"x","args":[],"env":[],"cwd":false}`,
	} {
		var spec CommandSpec
		if err := json.Unmarshal([]byte(raw), &spec); err == nil {
			t.Fatal("invalid source command accepted", raw)
		}
	}
	raw, err := json.Marshal(CommandSpec{Program: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"program":"x","args":[],"cwd":null,"env":[]}` {
		t.Fatal("Vec/null wire mismatch", string(raw))
	}
	var info HolderInfo
	if err := json.Unmarshal([]byte(`{"proto_major":1,"proto_minor":7,"holder_pid":42,"cols":80,"rows":24,"future":{"x":1}}`), &info); err != nil {
		t.Fatal(err)
	}
	if info.ProtoMajor != 1 || info.ProtoMinor != 7 || info.ChildPID != nil || info.Exited != nil || string(info.Meta) != "null" {
		t.Fatalf("%+v", info)
	}
	for _, raw := range []string{`{}`, `{"proto_major":1,"holder_pid":42,"cols":65536,"rows":24}`, `{"proto_major":-1,"holder_pid":42,"cols":80,"rows":24}`, `{"proto_major":1,"holder_pid":42,"cols":80,"rows":24,"started_at_ms":1.0}`} {
		if err := json.Unmarshal([]byte(raw), &info); err == nil {
			t.Fatal("invalid holder integer/schema accepted", raw)
		}
	}
}

func TestHolderSentInputDeliveryUnknownIsNotRetrySafeReset(t *testing.T) {
	if err := settleSentInput(errHolderConnectionReset); err == nil || !strings.Contains(err.Error(), "may or may not have reached the terminal") || !isDeliveryUnknown(err) {
		t.Fatal(err)
	}
	if err := settleSentInput(nil); err != nil {
		t.Fatal(err)
	}
	if err := settleSentInput(io.ErrClosedPipe); err != io.ErrClosedPipe {
		t.Fatal(err)
	}
}
