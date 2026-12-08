// Copyright 2026 Otto contributors. Licensed under the upstream BSD-style LICENSE.
package websocket

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"testing"
)

func ottoFixtureFrame(opcode byte, final bool, payload []byte) []byte {
	if final {
		opcode |= 0x80
	}
	out := []byte{opcode, 127}
	out = binary.BigEndian.AppendUint64(out, uint64(len(payload)))
	return append(out, payload...)
}
func TestOttoOptInFrameLimitKeepsUpstreamDefaultAndMessageLimit(t *testing.T) {
	for _, v := range []struct {
		name           string
		frame, message int64
		wire           []byte
		wantError      bool
		wantLength     int
	}{{"upstream-default", 0, 0, ottoFixtureFrame(BinaryMessage, true, make([]byte, 513)), false, 513}, {"exact-frame", 512, 0, ottoFixtureFrame(BinaryMessage, true, make([]byte, 512)), false, 512}, {"oversize-frame", 512, 0, ottoFixtureFrame(BinaryMessage, true, make([]byte, 513)), true, 0}, {"fragmented-total-larger", 512, 1024, append(ottoFixtureFrame(BinaryMessage, false, make([]byte, 300)), ottoFixtureFrame(continuationFrame, true, make([]byte, 300))...), false, 600}, {"independent-message-limit", 512, 512, append(ottoFixtureFrame(BinaryMessage, false, make([]byte, 300)), ottoFixtureFrame(continuationFrame, true, make([]byte, 300))...), true, 0}} {
		t.Run(v.name, func(t *testing.T) {
			var reply bytes.Buffer
			c := newTestConn(bytes.NewReader(v.wire), &reply, false)
			c.SetReadFrameLimit(v.frame)
			c.SetReadLimit(v.message)
			_, raw, err := c.ReadMessage()
			if v.wantError {
				if !errors.Is(err, ErrReadLimit) {
					t.Fatal(err)
				}
			} else if err != nil || len(raw) != v.wantLength {
				t.Fatal(len(raw), err)
			}
		})
	}
}
func TestOttoFrameLimitRejectsFromHeaderBeforeReadingPayload(t *testing.T) {
	header := []byte{0x82, 127}
	header = binary.BigEndian.AppendUint64(header, 17*1024*1024)
	var reply bytes.Buffer
	c := newTestConn(bytes.NewReader(header), &reply, false)
	c.SetReadFrameLimit(16 * 1024 * 1024)
	if _, _, err := c.ReadMessage(); !errors.Is(err, ErrReadLimit) || errors.Is(err, io.EOF) {
		t.Fatal("payload read preceded frame bound", err)
	}
}
