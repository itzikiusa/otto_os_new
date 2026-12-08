package ownedchild

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"testing"
)

func TestPresentHolderRawFrameNeverBecomesLegacyAbsence(t *testing.T) {
	raw, err := json.Marshal(validStart())
	if err != nil {
		t.Fatal(err)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(raw, &members); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{`null`, `{}`, `{"path":"","sha256":""}`, `{"path":null,"sha256":null}`} {
		t.Run(value, func(t *testing.T) {
			members["pty_holder"] = json.RawMessage(value)
			body, err := json.Marshal(members)
			if err != nil {
				t.Fatal(err)
			}
			var frame bytes.Buffer
			if err := binary.Write(&frame, binary.BigEndian, uint32(len(body))); err != nil {
				t.Fatal(err)
			}
			frame.Write(body)
			if _, err := ReadStart(&frame); err == nil {
				t.Fatal("explicit malformed holder became legacy absence", value)
			}
		})
	}
	delete(members, "pty_holder")
	body, err := json.Marshal(members)
	if err != nil {
		t.Fatal(err)
	}
	var legacy bytes.Buffer
	if err := binary.Write(&legacy, binary.BigEndian, uint32(len(body))); err != nil {
		t.Fatal(err)
	}
	legacy.Write(body)
	if _, err := ReadStart(&legacy); err != nil {
		t.Fatal("actual absent legacy role rejected", err)
	}
}
