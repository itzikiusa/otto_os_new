package pty

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"otto/internal/serdejson"
)

const HolderEnv = "OTTO_PTY_HOLDER"
const HolderReadyPrefix = "OTTO-PTY-HOLDER-READY "
const HolderErrorPrefix = "OTTO-PTY-HOLDER-ERROR "
const HolderProtoMajor uint32 = 1
const HolderProtoMinor uint32 = 2
const holderVersion = "otto-pty 0.2.0"
const maxHolderFrame = 64 << 20
const (
	frameHello      byte = 0x01
	frameHelloAck   byte = 0x02
	frameSnapshot   byte = 0x03
	frameOutput     byte = 0x04
	frameExited     byte = 0x05
	frameSuperseded byte = 0x06
	frameInput      byte = 0x10
	frameInputAck   byte = 0x11
	frameResize     byte = 0x12
	frameHistoryCap byte = 0x13
	frameRelease    byte = 0x7e
	frameKill       byte = 0x7f
)

func encodeFrame(kind byte, payload []byte) []byte {
	out := make([]byte, 5+len(payload))
	out[0] = kind
	binary.BigEndian.PutUint32(out[1:5], uint32(len(payload)))
	copy(out[5:], payload)
	return out
}
func readFrame(reader io.Reader) (byte, []byte, error) {
	var header [5]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		return 0, nil, err
	}
	length := binary.BigEndian.Uint32(header[1:])
	if length > maxHolderFrame {
		return 0, nil, errors.New("pty holder frame too large")
	}
	payload := make([]byte, int(length))
	if _, err := io.ReadFull(reader, payload); err != nil {
		return 0, nil, err
	}
	return header[0], payload, nil
}
func writeFrame(writer io.Writer, kind byte, payload []byte) error {
	data := encodeFrame(kind, payload)
	for len(data) > 0 {
		n, err := writer.Write(data)
		if n > 0 {
			data = data[n:]
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
	}
	return nil
}
func encodeGrid(cols, rows uint16) []byte {
	out := make([]byte, 4)
	binary.BigEndian.PutUint16(out, cols)
	binary.BigEndian.PutUint16(out[2:], rows)
	return out
}
func parseGrid(data []byte) (uint16, uint16, []byte, bool) {
	if len(data) < 4 {
		return 0, 0, nil, false
	}
	return binary.BigEndian.Uint16(data), binary.BigEndian.Uint16(data[2:]), data[4:], true
}

var stringElement = serdejson.Field{Kind: serdejson.String}
var pairElement = serdejson.Field{Kind: serdejson.Array, Element: &stringElement, Validate: func(raw json.RawMessage) error {
	var values []string
	if err := json.Unmarshal(raw, &values); err != nil {
		return err
	}
	if len(values) != 2 {
		return fmt.Errorf("invalid length %d, expected a tuple of size 2", len(values))
	}
	return nil
}}
var commandSchema = serdejson.Schema{Name: "CommandSpec", Fields: []serdejson.Field{{Name: "program", Kind: serdejson.String, Required: true}, {Name: "args", Kind: serdejson.Array, Element: &stringElement, Required: true}, {Name: "cwd", Kind: serdejson.String, Nullable: true}, {Name: "env", Kind: serdejson.Array, Element: &pairElement, Required: true}}}

func (c CommandSpec) MarshalJSON() ([]byte, error) {
	type wire CommandSpec
	v := wire(c)
	if v.Args == nil {
		v.Args = []string{}
	}
	if v.Env == nil {
		v.Env = [][2]string{}
	}
	return json.Marshal(v)
}
func (c *CommandSpec) UnmarshalJSON(raw []byte) error {
	fields, err := serdejson.Parse(raw, commandSchema)
	if err != nil {
		return err
	}
	var result CommandSpec
	if err := json.Unmarshal(fields["program"], &result.Program); err != nil {
		return err
	}
	if err := json.Unmarshal(fields["args"], &result.Args); err != nil {
		return err
	}
	if v, ok := fields["cwd"]; ok {
		if err := json.Unmarshal(v, &result.CWD); err != nil {
			return err
		}
	}
	if err := json.Unmarshal(fields["env"], &result.Env); err != nil {
		return err
	}
	*c = result
	return nil
}
func integerField(name string, bits int, signed, required, optional bool) serdejson.Field {
	return serdejson.Field{Name: name, Kind: serdejson.Value, Required: required, Default: !required, Nullable: optional, Validate: func(raw json.RawMessage) error {
		if bytes.Equal(raw, []byte("null")) {
			return fmt.Errorf("invalid type: null, expected an integer")
		}
		if signed {
			if bits == 32 {
				var value int32
				return json.Unmarshal(raw, &value)
			}
			var value int64
			return json.Unmarshal(raw, &value)
		}
		switch bits {
		case 16:
			var value uint16
			return json.Unmarshal(raw, &value)
		case 32:
			var value uint32
			return json.Unmarshal(raw, &value)
		default:
			var value uint64
			return json.Unmarshal(raw, &value)
		}
	}}
}

type holderHello struct {
	ProtoMajor uint32 `json:"proto_major"`
	ProtoMinor uint32 `json:"proto_minor"`
	Client     string `json:"client"`
}

var helloSchema = serdejson.Schema{Name: "Hello", Fields: []serdejson.Field{integerField("proto_major", 32, false, true, false), integerField("proto_minor", 32, false, false, false), {Name: "client", Kind: serdejson.String, Default: true}}}

func (h *holderHello) UnmarshalJSON(raw []byte) error {
	fields, err := serdejson.Parse(raw, helloSchema)
	if err != nil {
		return err
	}
	type wire holderHello
	var result wire
	if err := decodeFields(fields, &result); err != nil {
		return err
	}
	*h = holderHello(result)
	return nil
}
func ourHello() []byte {
	raw, _ := json.Marshal(holderHello{ProtoMajor: HolderProtoMajor, ProtoMinor: HolderProtoMinor, Client: holderVersion})
	return raw
}

type HolderInfo struct {
	ProtoMajor       uint32          `json:"proto_major"`
	ProtoMinor       uint32          `json:"proto_minor"`
	HolderVersion    string          `json:"holder_version"`
	HolderPID        uint32          `json:"holder_pid"`
	ChildPID         *uint32         `json:"child_pid"`
	StartedAtMS      uint64          `json:"started_at_ms"`
	Cols             uint16          `json:"cols"`
	Rows             uint16          `json:"rows"`
	Exited           *int32          `json:"exited"`
	Meta             json.RawMessage `json:"meta"`
	LastOutputUnixMS uint64          `json:"last_output_unix_ms"`
}

var infoSchema = serdejson.Schema{Name: "HolderInfo", Fields: []serdejson.Field{integerField("proto_major", 32, false, true, false), integerField("proto_minor", 32, false, false, false), {Name: "holder_version", Kind: serdejson.String, Default: true}, integerField("holder_pid", 32, false, true, false), integerField("child_pid", 32, false, false, true), integerField("started_at_ms", 64, false, false, false), integerField("cols", 16, false, true, false), integerField("rows", 16, false, true, false), integerField("exited", 32, true, false, true), {Name: "meta", Kind: serdejson.Value, Nullable: true, Default: true}, integerField("last_output_unix_ms", 64, false, false, false)}}

func (h *HolderInfo) UnmarshalJSON(raw []byte) error {
	fields, err := serdejson.Parse(raw, infoSchema)
	if err != nil {
		return err
	}
	type wire HolderInfo
	result := wire{Meta: json.RawMessage("null")}
	if err := decodeFields(fields, &result); err != nil {
		return err
	}
	*h = HolderInfo(result)
	return nil
}

type InputAck struct {
	Seq    uint64  `json:"seq"`
	Error  *string `json:"error"`
	Closed bool    `json:"closed"`
}

var ackSchema = serdejson.Schema{Name: "InputAck", Fields: []serdejson.Field{integerField("seq", 64, false, true, false), {Name: "error", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "closed", Kind: serdejson.Bool, Default: true}}}

func (a *InputAck) UnmarshalJSON(raw []byte) error {
	fields, err := serdejson.Parse(raw, ackSchema)
	if err != nil {
		return err
	}
	type wire InputAck
	var result wire
	if err := decodeFields(fields, &result); err != nil {
		return err
	}
	*a = InputAck(result)
	return nil
}

type HolderSpawn struct {
	Socket         string          `json:"socket"`
	Command        CommandSpec     `json:"command"`
	Cols           uint16          `json:"cols"`
	Rows           uint16          `json:"rows"`
	Meta           json.RawMessage `json:"meta"`
	OrphanTTLSecs  *uint64         `json:"orphan_ttl_secs"`
	ExitLingerSecs *uint64         `json:"exit_linger_secs"`
}

var spawnSchema = serdejson.Schema{Name: "HolderSpawn", Fields: []serdejson.Field{{Name: "socket", Kind: serdejson.String, Required: true}, {Name: "command", Kind: serdejson.Struct, Schema: &commandSchema, Required: true}, integerField("cols", 16, false, true, false), integerField("rows", 16, false, true, false), {Name: "meta", Kind: serdejson.Value, Nullable: true, Default: true}, integerField("orphan_ttl_secs", 64, false, false, true), integerField("exit_linger_secs", 64, false, false, true)}}

func (h *HolderSpawn) UnmarshalJSON(raw []byte) error {
	fields, err := serdejson.Parse(raw, spawnSchema)
	if err != nil {
		return err
	}
	type wire HolderSpawn
	result := wire{Meta: json.RawMessage("null")}
	if err := decodeFields(fields, &result); err != nil {
		return err
	}
	*h = HolderSpawn(result)
	return nil
}
func decodeFields(fields map[string]json.RawMessage, target any) error {
	raw, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, target)
}

// Holder launch errors travel on one line; raw request contents never enter argv.
func holderFailureLine(message string) string {
	return HolderErrorPrefix + strings.ReplaceAll(message, "\n", " ") + "\n"
}
