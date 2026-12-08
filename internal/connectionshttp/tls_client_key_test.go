package connectionshttp

import (
	"context"
	"encoding/json"
	"otto/internal/connectionsrepo"
	"strings"
	"testing"
)

const (
	fixtureClientKeyPEM1 = "-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQFixtureKeyOne\n-----END PRIVATE KEY-----\n"
	fixtureClientKeyPEM2 = "-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQFixtureKeyTwo\n-----END PRIVATE KEY-----\n"
	fixtureClientCertPEM = "-----BEGIN CERTIFICATE-----\nMIIDFixtureClientCert\n-----END CERTIFICATE-----\n"
	fixtureCACertPEM     = "-----BEGIN CERTIFICATE-----\nMIIDFixtureCACert\n-----END CERTIFICATE-----\n"
)

func tlsParamsFrom(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	p, e := paramsMap(raw)
	if e != nil {
		t.Fatal(e)
	}
	tls, _ := p["tls"].(map[string]any)
	return tls
}

func TestTLSClientKeyStoredInSecretStoreAndNeverLeakedInSQLiteOrHTTP(t *testing.T) {
	f := setup(t)
	ctx := context.Background()

	createBody, e := json.Marshal(map[string]any{
		"name":   "ClickHouse mTLS",
		"kind":   "clickhouse",
		"secret": "db-password-fixture",
		"params": map[string]any{
			"host": "127.0.0.1",
			"port": 8443,
			"user": "ch_user",
			"tls": map[string]any{
				"mode":        "required",
				"verify":      true,
				"ca_cert":     fixtureCACertPEM,
				"client_cert": fixtureClientCertPEM,
				"client_key":  fixtureClientKeyPEM1,
				"server_name": "localhost",
			},
		},
	})
	if e != nil {
		t.Fatal(e)
	}

	w := req(t, f, "POST", "/workspaces/w/connections", string(createBody))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "BEGIN PRIVATE KEY") || strings.Contains(w.Body.String(), "FixtureKeyOne") {
		t.Fatal("POST response leaked plaintext client_key PEM:", w.Body.String())
	}
	created := conn(t, w)
	tlsObj := tlsParamsFrom(t, created.Params)
	keyRef, _ := tlsObj["client_key_ref"].(string)
	if keyRef == "" || tlsObj["has_client_key"] != true {
		t.Fatalf("expected client_key_ref and has_client_key=true, got %#v", tlsObj)
	}
	if _, leaked := tlsObj["client_key"]; leaked {
		t.Fatalf("client_key field still present in POST response: %#v", tlsObj)
	}
	if tlsObj["ca_cert"] != fixtureCACertPEM || tlsObj["client_cert"] != fixtureClientCertPEM || tlsObj["server_name"] != "localhost" {
		t.Fatalf("non-secret TLS fields corrupted: %#v", tlsObj)
	}

	// Verify raw SQLite params_json contains ZERO private key PEM.
	var paramsJSON string
	if e := f.s.Reader.QueryRowContext(ctx, `SELECT params_json FROM connections WHERE id=?`, created.ID).Scan(&paramsJSON); e != nil {
		t.Fatal(e)
	}
	if strings.Contains(paramsJSON, "BEGIN PRIVATE KEY") || strings.Contains(paramsJSON, "FixtureKeyOne") {
		t.Fatal("SQLite params_json stored plaintext client_key PEM:", paramsJSON)
	}

	// Verify SecretStore holds both password and exact TLS private key PEM.
	gotKey, ok, e := f.secret.Get(keyRef)
	if e != nil || !ok || gotKey != fixtureClientKeyPEM1 {
		t.Fatalf("SecretStore missing exact client_key PEM: ok=%v err=%v", ok, e)
	}
	gotPw, ok, e := f.secret.Get(*created.SecretRef)
	if e != nil || !ok || gotPw != "db-password-fixture" {
		t.Fatalf("SecretStore missing password: ok=%v err=%v", ok, e)
	}

	// Verify GET /workspaces/w/connections never leaks plaintext client_key PEM.
	w = req(t, f, "GET", "/workspaces/w/connections", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "BEGIN PRIVATE KEY") || strings.Contains(w.Body.String(), "FixtureKeyOne") {
		t.Fatal("GET list leaked plaintext client_key PEM:", w.Body.String())
	}

	// PATCH unrelated fields without sending client_key -> preserves existing ref and secret.
	patchPreserve, _ := json.Marshal(map[string]any{
		"name": "ClickHouse mTLS Renamed",
		"kind": "clickhouse",
		"params": map[string]any{
			"host": "127.0.0.1",
			"port": 9440,
			"user": "ch_user",
			"tls": map[string]any{
				"mode":        "required",
				"verify":      true,
				"ca_cert":     fixtureCACertPEM,
				"client_cert": fixtureClientCertPEM,
				"server_name": "ch.internal",
			},
		},
	})
	w = req(t, f, "PATCH", "/connections/"+created.ID, string(patchPreserve))
	updated := conn(t, w)
	tlsAfterPreserve := tlsParamsFrom(t, updated.Params)
	if tlsAfterPreserve["client_key_ref"] != keyRef || tlsAfterPreserve["has_client_key"] != true {
		t.Fatalf("PATCH unrelated fields lost client_key_ref: %#v", tlsAfterPreserve)
	}
	if v, ok, e := f.secret.Get(keyRef); e != nil || !ok || v != fixtureClientKeyPEM1 {
		t.Fatalf("PATCH unrelated fields disturbed SecretStore entry: ok=%v err=%v", ok, e)
	}

	// PATCH rotating client_key to a new PEM -> rotates ref, reclaims old secret, evicts cache.
	f.forgot = nil
	patchRotate, _ := json.Marshal(map[string]any{
		"name": "ClickHouse mTLS Rotated",
		"kind": "clickhouse",
		"params": map[string]any{
			"host": "127.0.0.1",
			"port": 9440,
			"user": "ch_user",
			"tls": map[string]any{
				"mode":        "required",
				"verify":      true,
				"ca_cert":     fixtureCACertPEM,
				"client_cert": fixtureClientCertPEM,
				"client_key":  fixtureClientKeyPEM2,
				"server_name": "ch.internal",
			},
		},
	})
	w = req(t, f, "PATCH", "/connections/"+created.ID, string(patchRotate))
	if w.Code != 200 || strings.Contains(w.Body.String(), "BEGIN PRIVATE KEY") || strings.Contains(w.Body.String(), "FixtureKeyTwo") {
		t.Fatal("PATCH rotation leaked client_key PEM:", w.Code, w.Body.String())
	}
	rotated := conn(t, w)
	rotatedRef, _ := tlsParamsFrom(t, rotated.Params)["client_key_ref"].(string)
	if rotatedRef == "" || rotatedRef == keyRef {
		t.Fatalf("expected rotated client_key_ref != %q, got %q", keyRef, rotatedRef)
	}
	if _, ok, e := f.secret.Get(keyRef); e != nil || ok {
		t.Fatalf("old TLS client_key secret not reclaimed: ok=%v err=%v", ok, e)
	}
	if v, ok, e := f.secret.Get(rotatedRef); e != nil || !ok || v != fixtureClientKeyPEM2 {
		t.Fatalf("rotated TLS client_key not stored: ok=%v err=%v", ok, e)
	}
	if len(f.forgot) != 2 {
		t.Fatalf("expected ForgetSecret for old and new TLS key refs, got %#v", f.forgot)
	}

	// DELETE connection -> reclaims both SecretRef and TLS client_key_ref.
	f.forgot = nil
	w = req(t, f, "DELETE", "/connections/"+created.ID, "")
	if w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, ok, e := f.secret.Get(rotatedRef); e != nil || ok {
		t.Fatalf("DELETE did not reclaim TLS client_key secret: ok=%v err=%v", ok, e)
	}
	if _, ok, e := f.secret.Get(*rotated.SecretRef); e != nil || ok {
		t.Fatalf("DELETE did not reclaim top-level SecretRef: ok=%v err=%v", ok, e)
	}
	if len(f.forgot) != 2 {
		t.Fatalf("DELETE did not evict both SecretRef and TLS client_key_ref: %#v", f.forgot)
	}
}

func TestTLSClientKeyClearPathsAndAtomicRollback(t *testing.T) {
	cases := []struct {
		name      string
		patchTLS  any
		omitTLS   bool
		wantNoTLS bool
	}{
		{
			name:     "explicit_empty_client_key",
			patchTLS: map[string]any{"mode": "required", "verify": true, "client_cert": fixtureClientCertPEM, "client_key": ""},
		},
		{
			name:     "toggle_skip_verify_clears_stale_mtls",
			patchTLS: map[string]any{"mode": "required", "verify": false},
		},
		{
			name:     "tls_mode_disable",
			patchTLS: map[string]any{"mode": "disable", "verify": true},
		},
		{
			name:      "tls_null",
			patchTLS:  nil,
			wantNoTLS: true,
		},
		{
			name:      "tls_omitted",
			omitTLS:   true,
			wantNoTLS: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			createBody, _ := json.Marshal(map[string]any{
				"name": "mTLS " + tc.name,
				"kind": "clickhouse",
				"params": map[string]any{
					"host": "127.0.0.1",
					"port": 8443,
					"tls": map[string]any{
						"mode":        "required",
						"verify":      true,
						"client_cert": fixtureClientCertPEM,
						"client_key":  fixtureClientKeyPEM1,
					},
				},
			})
			created := conn(t, req(t, f, "POST", "/workspaces/w/connections", string(createBody)))
			oldRef, _ := tlsParamsFrom(t, created.Params)["client_key_ref"].(string)
			if oldRef == "" {
				t.Fatal("missing initial client_key_ref")
			}

			params := map[string]any{"host": "127.0.0.1", "port": 8443}
			if !tc.omitTLS {
				params["tls"] = tc.patchTLS
			}
			patchBody, _ := json.Marshal(map[string]any{
				"name":   "mTLS " + tc.name,
				"kind":   "clickhouse",
				"params": params,
			})
			updated := conn(t, req(t, f, "PATCH", "/connections/"+created.ID, string(patchBody)))
			if _, ok, e := f.secret.Get(oldRef); e != nil || ok {
				t.Fatalf("clear path %s did not delete SecretStore key: ok=%v err=%v", tc.name, ok, e)
			}
			tlsAfter := tlsParamsFrom(t, updated.Params)
			if tc.wantNoTLS {
				if tlsAfter != nil {
					t.Fatalf("expected nil tls after %s, got %#v", tc.name, tlsAfter)
				}
			} else {
				if _, has := tlsAfter["client_key_ref"]; has {
					t.Fatalf("stale client_key_ref after %s: %#v", tc.name, tlsAfter)
				}
				if _, has := tlsAfter["has_client_key"]; has {
					t.Fatalf("stale has_client_key after %s: %#v", tc.name, tlsAfter)
				}
				if _, has := tlsAfter["client_key"]; has {
					t.Fatalf("stale client_key after %s: %#v", tc.name, tlsAfter)
				}
			}
		})
	}

	// Atomic rollback on SQLite failure preserves old TLS key and reclaims new key.
	t.Run("failed_sqlite_rotation_preserves_old_key", func(t *testing.T) {
		f := setup(t)
		createBody, _ := json.Marshal(map[string]any{
			"name": "Rollback",
			"kind": "postgres",
			"params": map[string]any{
				"host": "127.0.0.1",
				"tls": map[string]any{
					"mode":        "required",
					"verify":      true,
					"client_cert": fixtureClientCertPEM,
					"client_key":  fixtureClientKeyPEM1,
				},
			},
		})
		created := conn(t, req(t, f, "POST", "/workspaces/w/connections", string(createBody)))
		oldRef, _ := tlsParamsFrom(t, created.Params)["client_key_ref"].(string)

		if _, e := f.s.Writer.Exec("CREATE TRIGGER reject_tls_update BEFORE UPDATE ON connections BEGIN SELECT RAISE(ABORT,'fixture SQL failure');END"); e != nil {
			t.Fatal(e)
		}
		rotateBody, _ := json.Marshal(map[string]any{
			"name": "Rollback",
			"kind": "postgres",
			"params": map[string]any{
				"host": "127.0.0.1",
				"tls": map[string]any{
					"mode":        "required",
					"verify":      true,
					"client_cert": fixtureClientCertPEM,
					"client_key":  fixtureClientKeyPEM2,
				},
			},
		})
		w := req(t, f, "PATCH", "/connections/"+created.ID, string(rotateBody))
		if w.Code != 500 {
			t.Fatal(w.Code, w.Body.String())
		}
		if v, ok, e := f.secret.Get(oldRef); e != nil || !ok || v != fixtureClientKeyPEM1 {
			t.Fatalf("failed SQLite update destroyed old TLS client key: ok=%v err=%v", ok, e)
		}
	})
}

func TestLegacyInlineTLSClientKeyMigratedOnGetAndForgedRefRejected(t *testing.T) {
	f := setup(t)
	ctx := context.Background()

	// Seed a legacy pre-fix SQLite row containing inline plaintext client_key PEM.
	legacyParams, _ := json.Marshal(map[string]any{
		"host": "127.0.0.1",
		"port": 5432,
		"tls": map[string]any{
			"mode":        "required",
			"verify":      true,
			"client_cert": fixtureClientCertPEM,
			"client_key":  fixtureClientKeyPEM1,
		},
	})
	legacy, e := f.repo.Create(ctx, connectionsrepo.NewConnection{
		Name:      "Legacy mTLS",
		Kind:      connectionsrepo.Postgres,
		Params:    legacyParams,
		CreatedBy: "root",
	})
	if e != nil {
		t.Fatal(e)
	}

	w := req(t, f, "GET", "/workspaces/w/connections", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "BEGIN PRIVATE KEY") || strings.Contains(w.Body.String(), "FixtureKeyOne") {
		t.Fatal("GET list leaked legacy inline client_key PEM:", w.Code, w.Body.String())
	}
	after, e := f.repo.Get(ctx, legacy.ID)
	if e != nil {
		t.Fatal(e)
	}
	if strings.Contains(string(after.Params), "BEGIN PRIVATE KEY") {
		t.Fatal("legacy inline client_key not stripped from SQLite:", string(after.Params))
	}
	migratedRef := tlsClientKeyRef(after.Params)
	if migratedRef == "" {
		t.Fatal("legacy inline client_key not migrated to client_key_ref:", string(after.Params))
	}
	if v, ok, e := f.secret.Get(migratedRef); e != nil || !ok || v != fixtureClientKeyPEM1 {
		t.Fatalf("migrated secret missing or altered: ok=%v err=%v", ok, e)
	}

	// Forged client_key_ref smuggling on POST must be stripped.
	forgedBody, _ := json.Marshal(map[string]any{
		"name": "Forged",
		"kind": "postgres",
		"params": map[string]any{
			"host": "127.0.0.1",
			"tls": map[string]any{
				"mode":           "required",
				"verify":         true,
				"client_cert":    fixtureClientCertPEM,
				"client_key_ref": migratedRef,
				"has_client_key": true,
			},
		},
	})
	forged := conn(t, req(t, f, "POST", "/workspaces/w/connections", string(forgedBody)))
	if tlsClientKeyRef(forged.Params) != "" {
		t.Fatalf("forged client_key_ref was persisted on POST: %s", string(forged.Params))
	}

	// Duplicate must not share original's client_key_ref.
	copied := conn(t, req(t, f, "POST", "/connections/"+legacy.ID+"/duplicate", ""))
	if tlsClientKeyRef(copied.Params) != "" {
		t.Fatalf("duplicated connection shared original client_key_ref: %s", string(copied.Params))
	}
	w = req(t, f, "DELETE", "/connections/"+copied.ID, "")
	if w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	if v, ok, e := f.secret.Get(migratedRef); e != nil || !ok || v != fixtureClientKeyPEM1 {
		t.Fatalf("deleting duplicate harmed original TLS key: ok=%v err=%v", ok, e)
	}
}
