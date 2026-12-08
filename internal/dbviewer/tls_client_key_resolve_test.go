package dbviewer

import (
	"context"
	"encoding/json"
	"otto/internal/connectionsrepo"
	"otto/internal/dbdrivers/model"
	"otto/internal/secrets"
	"sync"
	"testing"
	"time"
)

type tlsCaptureDriver struct {
	model.Driver
	engine model.Engine
	mu     sync.Mutex
	seen   []string
}

func (d *tlsCaptureDriver) Engine() model.Engine { return d.engine }
func (d *tlsCaptureDriver) Detach(string) model.Driver {
	return &tlsCaptureDriver{engine: d.engine}
}
func (d *tlsCaptureDriver) Close(context.Context, string) {}
func (d *tlsCaptureDriver) Test(_ context.Context, cfg model.Config) (model.TestResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	key := ""
	if cfg.TLS.ClientKey != nil {
		key = *cfg.TLS.ClientKey
	}
	d.seen = append(d.seen, key)
	return model.TestResult{OK: true, Message: "Connected"}, nil
}

func TestResolveInjectsTLSClientKeyFromSecretStoreAndPreservesLegacyAndProbeIsolation(t *testing.T) {
	_, store, c := accessFixture(t)
	ctx := context.Background()

	secretStore := secrets.NewFileStore(t.TempDir())
	const (
		pwRef     = "conn-pw-ref"
		pwVal     = "db-password-secret"
		keyRef    = "conn-tls-key-ref"
		keyPEM1   = "-----BEGIN PRIVATE KEY-----\nFixtureResolvedKeyOne\n-----END PRIVATE KEY-----\n"
		keyPEM2   = "-----BEGIN PRIVATE KEY-----\nFixtureResolvedKeyTwo\n-----END PRIVATE KEY-----\n"
		inlinePEM = "-----BEGIN PRIVATE KEY-----\nFixtureInlineLegacyKey\n-----END PRIVATE KEY-----\n"
		certPEM   = "-----BEGIN CERTIFICATE-----\nFixtureClientCert\n-----END CERTIFICATE-----\n"
	)
	mustOK(t, secretStore.Put(pwRef, pwVal))
	mustOK(t, secretStore.Put(keyRef, keyPEM1))

	capture := &tlsCaptureDriver{engine: model.Redis}
	drivers := []model.Driver{capture}
	for _, eng := range []model.Engine{model.Mysql, model.Mongodb, model.Clickhouse, model.Postgres} {
		drivers = append(drivers, &tlsCaptureDriver{engine: eng})
	}
	service := mustValue(New(store, Options{
		Registry:          mustValue(NewRegistry(drivers...)),
		Secrets:           secretStore,
		Parser:            resolutionParser{},
		ClosePhaseTimeout: time.Second,
	}))

	// 1. Saved connection with client_key_ref (zero plaintext client_key in SQLite).
	refParams, _ := json.Marshal(map[string]any{
		"host": "127.0.0.1",
		"port": 6379,
		"tls": map[string]any{
			"mode":           "required",
			"verify":         true,
			"client_cert":    certPEM,
			"client_key_ref": keyRef,
			"has_client_key": true,
		},
	})
	_, e := store.Writer.Exec(`UPDATE connections SET params_json=?, secret_ref=? WHERE id=?`, string(refParams), pwRef, c.ID)
	mustOK(t, e)

	r := mustValue(service.resolve(ctx, c.ID, "alice", nil, "db_query", false))
	defer r.release()
	if r.config.Password == nil || *r.config.Password != pwVal {
		t.Fatalf("expected password resolved, got %v", r.config.Password)
	}
	if r.config.TLS.ClientKey == nil || *r.config.TLS.ClientKey != keyPEM1 {
		t.Fatalf("expected TLS ClientKey resolved from SecretStore, got %v", r.config.TLS.ClientKey)
	}

	// Verify completion cache + ForgetSecret rotation updates resolved key & cache key.
	cached := mustValue(service.resolve(ctx, c.ID, "alice", nil, "db_query", true))
	cached.release()
	mustOK(t, secretStore.Put(keyRef, keyPEM2))
	service.ForgetSecret(keyRef)
	rotated := mustValue(service.resolve(ctx, c.ID, "alice", nil, "db_query", true))
	defer rotated.release()
	if rotated.config.TLS.ClientKey == nil || *rotated.config.TLS.ClientKey != keyPEM2 {
		t.Fatalf("expected rotated TLS ClientKey after ForgetSecret, got %v", rotated.config.TLS.ClientKey)
	}
	if rotated.preTunnelKey == r.preTunnelKey {
		t.Fatal("expected preTunnelKey/CacheKey to change after TLS client_key rotation")
	}

	// 2. Unsaved TestConfig MUST NOT resolve untrusted caller-supplied client_key_ref.
	mustValue(service.TestConfig(ctx, connectionsrepo.Redis, refParams, nil))
	capture.mu.Lock()
	unsavedGot := capture.seen[len(capture.seen)-1]
	capture.mu.Unlock()
	if unsavedGot != "" {
		t.Fatalf("unsaved TestConfig resolved untrusted client_key_ref: %q", unsavedGot)
	}

	// 3. Unsaved TestConfig with inline client_key PEM still works for ephemeral probes.
	ephemeralParams, _ := json.Marshal(map[string]any{
		"host": "127.0.0.1",
		"port": 6379,
		"tls": map[string]any{
			"mode":        "required",
			"verify":      true,
			"client_cert": certPEM,
			"client_key":  inlinePEM,
		},
	})
	mustValue(service.TestConfig(ctx, connectionsrepo.Redis, ephemeralParams, nil))
	capture.mu.Lock()
	ephemeralGot := capture.seen[len(capture.seen)-1]
	capture.mu.Unlock()
	if ephemeralGot != inlinePEM {
		t.Fatalf("unsaved TestConfig did not preserve inline client_key PEM: got %q", ephemeralGot)
	}

	// 4. TestSavedConfig forwards saved client_key_ref for authorized root probing proposed TLS edits.
	proposedParams, _ := json.Marshal(map[string]any{
		"host": "127.0.0.1",
		"port": 6380,
		"tls": map[string]any{
			"mode":        "required",
			"verify":      true,
			"client_cert": certPEM,
		},
	})
	mustValue(service.TestSavedConfig(ctx, c.ID, "root", connectionsrepo.Redis, proposedParams, nil))
	capture.mu.Lock()
	savedProbeGot := capture.seen[len(capture.seen)-1]
	capture.mu.Unlock()
	if savedProbeGot != keyPEM2 {
		t.Fatalf("TestSavedConfig did not inject saved client_key_ref: got %q", savedProbeGot)
	}

	// 5. Legacy inline SQLite row continues to resolve cleanly without SecretStore ref.
	_, e = store.Writer.Exec(`UPDATE connections SET params_json=? WHERE id=?`, string(ephemeralParams), c.ID)
	mustOK(t, e)
	legacyResolved := mustValue(service.resolve(ctx, c.ID, "alice", nil, "db_query", false))
	defer legacyResolved.release()
	if legacyResolved.config.TLS.ClientKey == nil || *legacyResolved.config.TLS.ClientKey != inlinePEM {
		t.Fatalf("legacy inline TLS client_key broken: got %v", legacyResolved.config.TLS.ClientKey)
	}
}
