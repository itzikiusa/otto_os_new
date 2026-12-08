package session

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/secrets"
	"otto/internal/settings"
	"otto/internal/state"
)

func TestPublicOriginsRejectCredentialsPathsAndRemoteHTTP(t *testing.T) {
	if got, err := ValidOrigin("https://rooms.example.test/"); err != nil || got != "https://rooms.example.test" {
		t.Fatal("public origin", err)
	}
	if _, err := ValidOrigin("http://127.0.0.1:7700"); err != nil {
		t.Fatal(err)
	}
	for _, url := range []string{"http://remote.test", "https://tauri.localhost", "https://user:password@host.test", "https://host.test/path", "https://host.test/#secret", "file:///tmp/room"} {
		if _, err := ValidOrigin(url); err == nil {
			t.Fatal("invalid source origin accepted")
		}
	}
}
func TestICEURLsNeverAcceptEmbeddedCredentials(t *testing.T) {
	if err := validICEURLs([]string{"turn:relay.test:3478?transport=udp"}, true); err != nil {
		t.Fatal(err)
	}
	for _, url := range []string{"turn:user:password@relay.test", "https://relay.test"} {
		if err := validICEURLs([]string{url}, true); err == nil {
			t.Fatal("invalid ICE URL")
		}
	}
}
func iceFixture(t *testing.T) (*ICE, *settings.SettingsRepo, *secrets.FileStore, string) {
	t.Helper()
	store, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	repo := settings.New(store)
	secretDir := t.TempDir()
	secretStore := secrets.NewFileStore(secretDir)
	ice, err := NewICE(ICEOptions{Settings: repo, Secrets: secretStore, BaseURL: "http://127.0.0.1:7700", Now: func() time.Time { return time.Date(2026, 10, 24, 0, 0, 0, 0, time.UTC) }})
	if err != nil {
		t.Fatal(err)
	}
	return ice, repo, secretStore, secretDir
}
func TestICEConfigurationSignsTURNOnlyWithSecret(t *testing.T) {
	ice, repo, _, _ := iceFixture(t)
	ctx := context.Background()
	req := RoomSettingsRequest{PublicOrigin: "https://rooms.example.test", STUNURLs: []string{"stun:relay.example.test:3478"}, TURNURLs: []string{"turn:relay.example.test:3478"}, RelayOnly: true}
	saved, err := ice.PutSettings(ctx, req)
	if err != nil || saved.TURNSecretConfigured {
		t.Fatal("initial settings", err)
	}
	event, err := ice.Configuration(ctx, "member-1")
	if err != nil || len(event.IceServers) != 1 || event.RelayConfigured || !event.RelayOnly {
		t.Fatal("unsigned TURN must not be advertised", err)
	}
	secret := "fixture-turn-secret"
	req.TURNSecret = &secret
	saved, err = ice.PutSettings(ctx, req)
	if err != nil || !saved.TURNSecretConfigured {
		t.Fatal("configured flag", err)
	}
	raw, err := repo.Get(ctx, "room_ice")
	if err != nil || bytes.Contains(raw, []byte(secret)) {
		t.Fatal("plaintext secret leaked into SQLite settings", err)
	}
	event, err = ice.Configuration(ctx, "member-1")
	if err != nil || !event.RelayConfigured || len(event.IceServers) != 2 {
		t.Fatal("TURN configuration", err)
	}
	turn := event.IceServers[1]
	if turn.Username == nil || *turn.Username != "1792800600:member-1" || turn.Credential == nil || *turn.Credential != "YELtSSY2NZKWJ29ynrThv5MwP/4=" {
		t.Fatal("source TURN REST HMAC/expiry mismatch")
	}
	empty := ""
	req.TURNSecret = &empty
	saved, err = ice.PutSettings(ctx, req)
	if err != nil || saved.TURNSecretConfigured {
		t.Fatal("secret deletion", err)
	}
}
func TestICEStoredValueFallbacksFilteringAndValidationOrdering(t *testing.T) {
	ice, repo, _, secretDir := iceFixture(t)
	ctx := context.Background()
	if err := repo.Put(ctx, "room_public_origin", json.RawMessage(`null`)); err != nil {
		t.Fatal(err)
	}
	if origin, err := ice.PublicOrigin(ctx); err != nil || origin != "http://127.0.0.1:7700" {
		t.Fatal("nonstring public-origin fallback", err)
	}
	if err := repo.Put(ctx, "room_ice", json.RawMessage(`{"stun_urls":[true,"stun:relay.test",1],"turn_urls":false,"relay_only":1}`)); err != nil {
		t.Fatal(err)
	}
	// A broken private SecretStore would fail a read. No TURN URL means source
	// Configuration must not read that store at all.
	if err := os.WriteFile(filepath.Join(secretDir, secrets.PlaintextFile), []byte("{invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	event, err := ice.Configuration(ctx, "member")
	if err != nil || len(event.IceServers) != 1 || event.RelayOnly || event.RelayConfigured {
		t.Fatal("source stored Value filters/no-secret-read", err)
	}
	if err := repo.Put(ctx, "room_ice", json.RawMessage(`{"turn_urls":["turn:user@relay.test"]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := ice.Configuration(ctx, "member"); err == nil || !strings.Contains(err.Error(), "without embedded credentials") {
		t.Fatal("invalid URL did not fail before secret access", err)
	}
}

func TestICESettingsPersistOnlyReferenceInSourceDaemonValueOrder(t *testing.T) {
	ice, repo, _, _ := iceFixture(t)
	ctx := context.Background()
	_, err := ice.PutSettings(ctx, RoomSettingsRequest{PublicOrigin: "https://rooms.example.test", STUNURLs: []string{"stun:relay.test"}, TURNURLs: []string{"turn:relay.test"}, RelayOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := repo.Get(ctx, "room_ice")
	if err != nil {
		t.Fatal(err)
	}
	want := `{"stun_urls":["stun:relay.test"],"turn_urls":["turn:relay.test"],"relay_only":true,"turn_secret_key":"otto:rooms:turn-shared-secret"}`
	if string(raw) != want {
		t.Fatal("source daemon preserve_order Value field order changed")
	}
}
