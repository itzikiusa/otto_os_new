package sessionhttp

import (
	"context"
	"encoding/json"
	"otto/internal/settings"
	"strings"
	"testing"
)

// Source rooms_api.rs:127-137: the actual route stores the TURN secret through
// the concrete secret store and publishes only its configured flag. This case
// requires no child, socket membership or installed keychain/profile.
func TestSourceRoomICEHTTPSettingsRedactSecretAndPersistReference(t *testing.T) {
	f := setup(t)
	body := `{"public_origin":"https://rooms.example.test","stun_urls":["stun:relay.example.test:3478"],"turn_urls":["turn:relay.example.test:3478"],"relay_only":true,"turn_secret":"fixture-shared-secret"}`
	for _, response := range [][]byte{
		request(t, f, "PUT", "/api/v1/room-settings", f.token, body, 200),
		request(t, f, "GET", "/api/v1/room-settings", f.token, "", 200),
	} {
		var value map[string]json.RawMessage
		if e := json.Unmarshal(response, &value); e != nil {
			t.Fatal(e)
		}
		if string(value["turn_secret_configured"]) != "true" {
			t.Fatal("configured TURN secret was not acknowledged")
		}
		if _, exists := value["turn_secret"]; exists || strings.Contains(string(response), "fixture-shared-secret") {
			t.Fatal("room settings exposed the private fixture secret")
		}
	}
	persisted, e := settings.New(f.store).Get(context.Background(), "room_ice")
	if e != nil {
		t.Fatal(e)
	}
	if strings.Contains(string(persisted), "fixture-shared-secret") {
		t.Fatal("room ICE settings persisted the private fixture secret")
	}
}
