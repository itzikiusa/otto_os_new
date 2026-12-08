package ownedchild

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestOptionalFinishedHolderRoundTripAndLegacyOmission(t *testing.T) {
	legacy := validStart()
	raw, err := json.Marshal(legacy)
	if err != nil || bytes.Contains(raw, []byte(`"pty_holder"`)) {
		t.Fatal("legacy selector gained an unselected helper", string(raw), err)
	}
	selected := legacy
	selected.PTYHolder = Artifact{Path: "/private/finished/otto-pty-holder", SHA256: strings.Repeat("c", 64)}
	var frame bytes.Buffer
	if err := WriteStart(&frame, selected); err != nil {
		t.Fatal(err)
	}
	got, err := ReadStart(&frame)
	if err != nil || got != selected {
		t.Fatalf("captured helper transport changed: got=%#v err=%v", got, err)
	}
	for _, bad := range []Artifact{{Path: "relative", SHA256: selected.PTYHolder.SHA256}, {Path: selected.PTYHolder.Path}, {SHA256: selected.PTYHolder.SHA256}} {
		selected.PTYHolder = bad
		if err := selected.Validate(); err == nil {
			t.Fatal("incomplete selected helper accepted", bad.Path)
		}
	}
}
