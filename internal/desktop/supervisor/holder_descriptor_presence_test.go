package supervisor

import (
	"encoding/json"
	"os"
	"testing"
)

func TestPresentPeerHolderDescriptorNeverBecomesLegacyAbsence(t *testing.T) {
	f := newFixtureSupervisor(t, "holder-presence")
	peer := peerFixture(t, f)
	raw, err := json.Marshal(peerDescriptor{Schema: 1, UID: uint32(os.Getuid()), Peer: peer})
	if err != nil {
		t.Fatal(err)
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatal(err)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(envelope["peer"], &members); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{`null`, `{}`, `{"path":"","sha256":""}`, `{"path":null,"sha256":null}`} {
		t.Run(value, func(t *testing.T) {
			members["pty_holder"] = json.RawMessage(value)
			body, err := json.Marshal(members)
			if err != nil {
				t.Fatal(err)
			}
			envelope["peer"] = body
			frame, err := json.Marshal(envelope)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := parsePeerDescriptor(frame); err == nil {
				t.Fatal("explicit malformed peer holder became legacy absence", value)
			}
		})
	}
	if _, err := parsePeerDescriptor(raw); err != nil {
		t.Fatal("actual absent legacy descriptor rejected", err)
	}
}
