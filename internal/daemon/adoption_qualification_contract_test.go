package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"otto/internal/audit"
	"otto/internal/auth"
	"otto/internal/authhttp"
	"otto/internal/config"
	"otto/internal/identity"
	"otto/internal/rbac"
	"otto/internal/secrets"
	"otto/internal/settings"
	"otto/internal/state"
)

type adoptionQualificationBackend struct {
	mu         sync.Mutex
	key        secrets.MasterKey
	gets       int
	writes     int
	unexpected bool
}

func (b *adoptionQualificationBackend) Get(service, account string) (string, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.gets++
	if service != secrets.ServiceName || account != secrets.MasterKeyAccount {
		b.unexpected = true
		return "", false, fmt.Errorf("qualification attempted non-master Keychain lookup")
	}
	return hex.EncodeToString(b.key[:]), true, nil
}
func (b *adoptionQualificationBackend) Add(string, string, string) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.writes++
	return false, fmt.Errorf("qualification must not create a Keychain key")
}
func (b *adoptionQualificationBackend) Set(string, string, string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.writes++
	return fmt.Errorf("qualification must not overwrite Keychain state")
}
func (b *adoptionQualificationBackend) Delete(string, string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.writes++
	return fmt.Errorf("qualification must not delete Keychain state")
}

// This qualifies the actual default daemon credential constructor on copied
// synthetic encrypted bytes. It is not an offline-only69-reference attestation,
// and does not claim native Keychain access or full adoption was performed.
func TestAdoptionQualificationCopiedEncryptedSecretsUseNormalDefaultMode(t *testing.T) {
	source, destination := t.TempDir(), t.TempDir()
	var key secrets.MasterKey
	for i := range key {
		key[i] = byte(i + 1)
	}
	encrypted, err := secrets.Seal(key, map[string]string{"connection-fixture-ref": "synthetic-connection-password", "mail-fixture-ref": "synthetic-mail-token"})
	if err != nil {
		t.Fatal(err)
	}
	sourceFile := filepath.Join(source, secrets.EncryptedFile)
	if err := os.WriteFile(sourceFile, encrypted, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(destination, secrets.EncryptedFile), encrypted, 0600); err != nil {
		t.Fatal(err)
	}
	sourceInfo, err := os.Stat(sourceFile)
	if err != nil {
		t.Fatal(err)
	}
	beforeDigest := sha256.Sum256(encrypted)
	backend := &adoptionQualificationBackend{key: key}
	// Exactly empty captured environment selects normal source mode; no forced
	// file/encrypted option and no compatibility legacy fallback are injected.
	credentials, administration := ownedCredentialBundleFromEnvironmentWithBackend(destination, []string{}, backend)
	if mode := administration.Status().Mode; mode != secrets.Encrypted {
		t.Fatalf("normal default failed to select copied encrypted file: %s", mode)
	}
	for _, tc := range []struct{ ref, want string }{{"connection-fixture-ref", "synthetic-connection-password"}, {"mail-fixture-ref", "synthetic-mail-token"}} {
		got, found, err := credentials.Get(tc.ref)
		if err != nil || !found || got != tc.want {
			t.Fatal("normal credential path did not resolve copied fixture reference")
		}
	}
	if _, found, err := credentials.Get("missing-fixture-ref"); err != nil || found {
		t.Fatal("normal credential path fabricated missing reference")
	}
	backend.mu.Lock()
	gets, writes, unexpected := backend.gets, backend.writes, backend.unexpected
	backend.mu.Unlock()
	if gets != 1 || writes != 0 || unexpected {
		t.Fatalf("qualification changed Keychain contract: gets=%d writes=%d unexpected=%v", gets, writes, unexpected)
	}
	for _, dir := range []string{source, destination} {
		raw, err := os.ReadFile(filepath.Join(dir, secrets.EncryptedFile))
		if err != nil {
			t.Fatal(err)
		}
		if sha256.Sum256(raw) != beforeDigest {
			t.Fatal("credential qualification mutated encrypted generation")
		}
		if _, err := os.Lstat(filepath.Join(dir, secrets.PlaintextFile)); !os.IsNotExist(err) {
			t.Fatal("credential qualification created plaintext state")
		}
	}
	afterInfo, err := os.Stat(sourceFile)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(sourceInfo, afterInfo) || sourceInfo.ModTime() != afterInfo.ModTime() {
		t.Fatal("credential qualification replaced original fixture")
	}
}

// This proves ordinary Login consumes an existing copied PHC hash and issues a
// genuine token through the normal auth repository. No onboarding/root creation,
// fake token, injected VerifyPassword, state.Open on a real profile, or daemon
// application/scheduler/channel/network construction is involved.
func TestAdoptionQualificationOrdinaryLoginUsesCopiedAccountAndPreservesSettings(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	source, destination := t.TempDir(), t.TempDir()
	original, err := state.Open(ctx, filepath.Join(source, "otto.db"))
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	t.Cleanup(func() {
		if !closed {
			_ = original.Close()
		}
	})
	const password = "synthetic-adoption-password"
	hash, err := rbac.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	user, err := identity.New(original).Create(ctx, "existing-fixture-account", hash, "Existing fixture account", true)
	if err != nil {
		t.Fatal(err)
	}
	const originalListener = `{"enabled":true,"port":7701}`
	if err := settings.New(original).Put(ctx, "network_listener", json.RawMessage(originalListener)); err != nil {
		t.Fatal(err)
	}
	if err := original.Close(); err != nil {
		t.Fatal(err)
	}
	closed = true
	sourceFile := filepath.Join(source, "otto.db")
	raw, err := os.ReadFile(sourceFile)
	if err != nil {
		t.Fatal(err)
	}
	beforeDigest := sha256.Sum256(raw)
	if err := os.WriteFile(filepath.Join(destination, "otto.db"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	copied, err := state.Open(ctx, filepath.Join(destination, "otto.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = copied.Close() })
	users, tokens := identity.New(copied), auth.New(copied)
	audits := audit.New(copied)
	handler, err := authhttp.New(authhttp.Options{Users: users, Tokens: tokens, Limits: authhttp.NewLimits(time.Now),
		Audit: func(ctx context.Context, input authhttp.AuditEntry) {
			if _, err := audits.Insert(ctx, audit.NewAuditEntry{UserID: input.UserID, Action: input.Action, Target: input.Target, IP: input.IP}); err != nil {
				t.Error("normal audit failed")
			}
		},
		ResolveClient: func(*http.Request) authhttp.ClientIdentity {
			return authhttp.ClientIdentity{IP: netip.MustParseAddr("127.0.0.1"), Local: true}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	login := func(supplied string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]string{"username": user.Username, "password": supplied})
		request := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	rejected := login("wrong-synthetic-password")
	if rejected.Code != http.StatusUnauthorized {
		t.Fatalf("normal Login accepted wrong password/status=%d", rejected.Code)
	}
	response := login(password)
	if response.Code != http.StatusOK {
		t.Fatalf("normal copied-account Login failed/status=%d", response.Code)
	}
	var result struct {
		Token string        `json:"token"`
		User  identity.User `json:"user"`
	}
	if json.Unmarshal(response.Body.Bytes(), &result) != nil || result.Token == "" || result.Token == "mock-token" || result.User.ID != user.ID {
		t.Fatal("Login did not retain copied identity and real token")
	}
	actor, err := tokens.Authenticate(ctx, result.Token)
	if err != nil || actor.RealUser.ID != user.ID || actor.EffectiveUser.ID != user.ID {
		t.Fatal("Login token did not authenticate through normal repository")
	}
	record, err := users.GetByUsername(ctx, user.Username)
	if err != nil || record.PasswordHash != hash {
		t.Fatal("qualification rewrote copied password hash")
	}
	stored, err := settings.New(copied).Get(ctx, "network_listener")
	if err != nil || string(stored) != originalListener {
		t.Fatal("qualification disabled original settings instead of holding runtime activation")
	}
	if bytes.Contains(response.Body.Bytes(), []byte(password)) || bytes.Contains(response.Body.Bytes(), []byte(hash)) {
		t.Fatal("Login exposed copied password material")
	}
	after, err := os.ReadFile(sourceFile)
	if err != nil || sha256.Sum256(after) != beforeDigest {
		t.Fatal("qualification mutated original synthetic profile")
	}
}

// Direct current-runtime RED: the adopted marker must be meaningful on every
// ordinary daemon entry, not only when a caller happens to invoke adoption API.
// Malformed SYNTHETIC SQLite bytes guarantee the old unguarded path fails before
// application/scheduler/channel construction; its lock-file side effect proves
// that it nevertheless passed the required pre-profile adoption gate.
func TestAdoptionUnselectedAdoptedProfileRefusesBeforeAnyOwnedState(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "otto.db")
	original := []byte("synthetic-invalid-sqlite-never-a-real-profile")
	if err := os.WriteFile(db, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "OTTO_MIGRATION_ADOPTED_PROFILE"), []byte(`{"generation":"`+fmt.Sprintf("%064x", 1)+`","state":"normal"}`), 0600); err != nil {
		t.Fatal(err)
	}
	server, err := New(config.Config{DataDir: dir, Host: "127.0.0.1", Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := server.Run(ctx); err == nil {
		t.Fatal("unselected adopted profile acquired normal daemon runtime")
	}
	if _, err := os.Lstat(filepath.Join(dir, "ottod.lock")); !os.IsNotExist(err) {
		t.Fatal("unselected adopted profile reached profile-lock creation before refusal")
	}
	after, err := os.ReadFile(db)
	if err != nil || !bytes.Equal(after, original) {
		t.Fatal("unselected adopted profile reached state mutation")
	}
}
func TestAdoptionOrdinaryUnselectedProfileRetainsExistingStartupContract(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "otto.db"), []byte("synthetic-invalid-sqlite"), 0600); err != nil {
		t.Fatal(err)
	}
	server, err := New(config.Config{DataDir: dir, Host: "127.0.0.1", Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := server.Run(ctx); err == nil {
		t.Fatal("invalid ordinary fixture unexpectedly booted")
	}
	if _, err := os.Lstat(filepath.Join(dir, "ottod.lock")); err != nil {
		t.Fatal("ordinary no-selection startup was redirected to adoption instead of its existing state-open path")
	}
}
