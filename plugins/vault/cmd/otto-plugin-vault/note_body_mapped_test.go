//go:build unix

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"testing"
)

func TestMappedNoteUsesBytesFromSnapshot(t *testing.T) {
	input := bytes.NewReader(binary.BigEndian.AppendUint32(nil, 12))
	var output bytes.Buffer
	if err := noteBodyMapped(input, &output, []byte("# First\nbodyINACTIVE")); err != nil {
		t.Fatal(err)
	}
	length := binary.BigEndian.Uint32(output.Next(4))
	var reply noteBodyReply
	if err := json.Unmarshal(output.Next(int(length)), &reply); err != nil {
		t.Fatal(err)
	}
	if len(reply.Output.Headings) != 1 || reply.Output.Headings[0].Text != "First" || reply.Output.WordCount != 3 {
		t.Fatalf("wrong prefix projection: %+v", reply)
	}
}

func TestMappedNoteRejectsInvalidLengthWithoutAReply(t *testing.T) {
	input := bytes.NewReader(binary.BigEndian.AppendUint32(nil, 4))
	var output bytes.Buffer
	if err := noteBodyMapped(input, &output, []byte("abc")); err == nil || output.Len() != 0 {
		t.Fatalf("accepted invalid length: %v %v", err, output.Len())
	}
}

func TestMappedNoteReportsOnlySampledBoundedTiming(t *testing.T) {
	const sampled = "00-0123456789abcdef0123456789abcdef-0123456789abcdef-01"
	const unsampled = "00-0123456789abcdef0123456789abcdef-0123456789abcdef-00"
	const secret = "00-0123456789abcdef0123456789abcdef-0123456789abcdef-99"
	const highBit = uint32(1 << 31)
	raw := binary.BigEndian.AppendUint32(nil, 0)
	raw = binary.BigEndian.AppendUint32(raw, 12)
	raw = append(binary.BigEndian.AppendUint32(raw, highBit|12), sampled...)
	raw = append(binary.BigEndian.AppendUint32(raw, highBit|12), unsampled...)
	raw = append(binary.BigEndian.AppendUint32(raw, highBit|12), secret...)
	var output bytes.Buffer
	if err := noteBodyMapped(bytes.NewReader(raw), &output, []byte("# First\nbody")); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		length := binary.BigEndian.Uint32(output.Next(4))
		payload := output.Next(int(length))
		var reply struct {
			SampledTelemetry bool `json:"sampled_telemetry,omitempty"`
			Telemetry        *struct {
				DurationNS uint64 `json:"duration_ns"`
				Outcome    string `json:"outcome"`
			} `json:"telemetry,omitempty"`
		}
		if err := json.Unmarshal(payload, &reply); err != nil {
			t.Fatal(err)
		}
		if reply.SampledTelemetry != (i == 0) || (reply.Telemetry != nil) != (i == 2) {
			t.Fatalf("frame %d has unexpected telemetry: %s", i, payload)
		}
		if reply.Telemetry != nil && (reply.Telemetry.DurationNS == 0 || reply.Telemetry.Outcome != "ok") {
			t.Fatalf("frame %d has invalid timing: %+v", i, reply.Telemetry)
		}
		for _, metadata := range []string{"traceparent", sampled, unsampled, secret} {
			if bytes.Contains(payload, []byte(metadata)) {
				t.Fatalf("worker echoed metadata in frame %d", i)
			}
		}
	}
}

func TestMappedReadHashCoversTheFullSnapshotButMetadataStartsAtBody(t *testing.T) {
	prefix := []byte("---\r\ntitle: Déjà vu\r\n---\r\n")
	note := append(append([]byte{}, prefix...), []byte("# Heading [[target]]\r\n#runtime")...)
	frame := binary.BigEndian.AppendUint32(nil, 0)
	frame = binary.BigEndian.AppendUint32(frame, 1<<30|uint32(len(note)))
	frame = binary.BigEndian.AppendUint32(frame, uint32(len(prefix)))
	var output bytes.Buffer
	if err := noteBodyMapped(bytes.NewReader(frame), &output, note); err != nil {
		t.Fatal(err)
	}
	type readReply struct {
		NoteRead bool   `json:"note_read"`
		SHA256   string `json:"sha256"`
		Output   struct {
			Headings []struct {
				Text string `json:"text"`
				Line int    `json:"line"`
			} `json:"headings"`
			WordCount int `json:"word_count"`
		} `json:"output"`
	}
	projection := func() readReply {
		t.Helper()
		size := binary.BigEndian.Uint32(output.Next(4))
		var reply readReply
		if err := json.Unmarshal(output.Next(int(size)), &reply); err != nil {
			t.Fatal(err)
		}
		return reply
	}
	if handshake := projection(); !handshake.NoteRead || handshake.SHA256 != "" {
		t.Fatalf("incorrect startup negotiation: %+v", handshake)
	}
	reply := projection()
	hash := sha256.Sum256(note)
	if reply.SHA256 != hex.EncodeToString(hash[:]) ||
		len(reply.Output.Headings) != 1 || reply.Output.Headings[0].Line != 0 ||
		reply.Output.Headings[0].Text != "Heading [[target]]" || reply.Output.WordCount != 4 {
		t.Fatalf("incorrect snapshot projection: %+v", reply)
	}
}

func TestMappedReadRejectsOutOfRangeOffset(t *testing.T) {
	frame := binary.BigEndian.AppendUint32(nil, 1<<30|1)
	frame = binary.BigEndian.AppendUint32(frame, 2)
	var output bytes.Buffer
	if err := noteBodyMapped(bytes.NewReader(frame), &output, []byte{'a'}); err == nil || output.Len() != 0 {
		t.Fatalf("read accepted out-of-range offset: %v, %q", err, output.String())
	}
}
