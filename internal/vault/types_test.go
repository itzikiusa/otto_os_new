package vault

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSourceDomainWireShapes(t *testing.T) {
	raw, e := json.Marshal(GraphPayload{Paths: []string{"a"}, Flags: []uint8{NodeGhost, NodeAttachment}, Edges: []uint32{0, 1}})
	if e != nil {
		t.Fatal(e)
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil || string(obj["flags"]) != "[1,8]" {
		t.Fatal(string(raw))
	}
	raw, e = json.Marshal(VaultStatus{ID: 1})
	if e != nil || strings.Contains(string(raw), "tracked_recovery") {
		t.Fatal(string(raw), e)
	}
	if !strings.Contains(string(raw), `"generation":null`) {
		t.Fatal(string(raw))
	}
	raw, e = json.Marshal(VaultRevisionDetail{Revision: VaultRevision{ID: "r", AfterHash: "h"}, After: "body"})
	if e != nil || strings.Contains(string(raw), `"revision"`) || !strings.Contains(string(raw), `"id":"r"`) {
		t.Fatal(string(raw), e)
	}
	var n NoteMeta
	if e = json.Unmarshal([]byte(`{}`), &n); e != nil {
		t.Fatal(e)
	}
	if n.ContentIndexStatus != ContentFull {
		t.Fatal(n)
	}
	for _, status := range []string{`"nope"`, `null`, `1`} {
		var c ContentIndexStatus
		if e = json.Unmarshal([]byte(status), &c); e == nil {
			t.Fatal("invalid content index status", status)
		}
	}
	if TypeUntyped != "untyped" || TypeGhost != "unresolved" || TypeTag != "tag" || ServiceRoot != "/" || NodeReserved != 4 {
		t.Fatal("source graph labels")
	}
}
