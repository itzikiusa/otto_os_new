package main

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestPlanInterruptedThreadRecovery(t *testing.T) {
	const wire = `{"version":1,"input":{"recovery":{"sessions":[[
		{"kind":"turn","status":"completed","ordinal":16},
		{"kind":"turn","status":"running","ordinal":8},
		{"kind":"turn","status":"pending","ordinal":8},
		{"kind":"item","status":"completed","streaming":true},
		{"kind":"item","status":"waiting"},
		{"kind":"item","status":"cancelled"},
		{"kind":"request","status":"pending"},
		{"kind":"request","status":"resolved"},
		{"kind":"provider","status":"stopped","background":true},
		{"kind":"ignored"}
	], []]}}}`
	got := process([]byte(wire))
	if got.Error != "" {
		t.Fatalf("recovery dispatch failed: %s", got.Error)
	}
	packet, err := json.Marshal(got.Output)
	if err != nil {
		t.Fatal(err)
	}
	const expected = `[{"settle":[false,true,true,true,true,false,true,false,true,false],"latest_turn":0,"cut_turn":1,"background_cut":true},{"settle":[],"latest_turn":null,"cut_turn":null,"background_cut":false}]`
	var want, result any
	if json.Unmarshal(packet, &result) != nil || json.Unmarshal([]byte(expected), &want) != nil || !reflect.DeepEqual(result, want) {
		t.Fatalf("recovery plan %s, want %s", packet, expected)
	}
}

func TestRecoveryRejectsMixedOperation(t *testing.T) {
	got := process([]byte(`{"version":1,"input":{"recovery":{"sessions":[]},"latest_reply":{"turns":[]}}}`))
	if got.Error == "" {
		t.Fatal("accepted ambiguous recovery operation")
	}
}
