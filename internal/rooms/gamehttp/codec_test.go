package gamehttp

import (
	"otto/internal/rooms/games"
	"testing"
)

func TestSourceTaggedUnitCommandsIgnoreBufferedMapExtras(t *testing.T) {
	for _, kind := range []string{"ping", "leave", "rematch"} {
		c, e := parseCommand([]byte(`{"type":"` + kind + `","extra":1,"extra":{"x":true}}`))
		if e != nil || string(c.Type) != kind {
			t.Fatalf("source internally tagged unit map extras: %s %v", kind, e)
		}
	}
}
func TestSourceCommandTypedEnvelopes(t *testing.T) {
	valid := []string{`{"type":"ready","ready":true}`, `["ready",true]`, `{"type":"start","round":18446744073709551615,"generation":0}`, `{"type":"input","round":1,"generation":2,"seq":1,"data":{}}`, `{"type":"finish","round":1,"generation":2,"result":null}`, `["ping"]`}
	for _, raw := range valid {
		if _, e := parseCommand([]byte(raw)); e != nil {
			t.Fatal(raw, e)
		}
	}
	invalid := []string{`{"Type":"ping"}`, `{"type":"bogus"}`, `{"type":"ready","ready":null}`, `{"type":"ready","ready":true,"ready":false}`, `{"type":"ready","ready":true,"extra":1}`, `{"type":"ready","ready":true,"type":"ready"}`, `{"type":"start","round":1.0,"generation":0}`, `{"type":"start","round":-1,"generation":0}`, `{"type":"start","round":18446744073709551616,"generation":0}`, `{"type":"input","round":1,"generation":2,"seq":1}`, `{"type":"ping","extra":"\ud800"}`, `["ping",1]`, `{"type":"ping"} true`}
	for _, raw := range invalid {
		if _, e := parseCommand([]byte(raw)); e == nil {
			t.Fatal("accepted", raw)
		}
	}
	c, e := parseCommand([]byte(`{"type":"ping"}`))
	if e != nil || c.Type != games.Ping {
		t.Fatal(e)
	}
}
