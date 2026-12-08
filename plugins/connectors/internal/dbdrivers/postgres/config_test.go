package postgres

import (
	"crypto/tls"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
)

func fixtureConfig() dbconfig.ResolvedConfig {
	return dbconfig.ResolvedConfig{Engine: dbconfig.Postgres, Host: "127.0.0.1", Port: 5432,
		User: ptr("fixture-user"), Password: ptr("fixture-password"), Database: ptr("fixture-db"),
		TLS: dbconfig.TLSConfig{Mode: dbconfig.Disabled}, Params: map[string]json.RawMessage{}}
}

func TestPoolConfigPinsSourceBoundsAndDoesNotReinterpretOpaqueCredentials(t *testing.T) {
	cfg := fixtureConfig()
	cfg.Host = "::1"
	cfg.User = ptr(`u'\\@#`)
	cfg.Password = ptr(`p'\n&?=secret`)
	pool, err := configForPool(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if pool.MaxConns != 4 || pool.MaxConnIdleTime != 300*time.Second || pool.MaxConnLifetime != 30*time.Minute || pool.ConnConfig.ConnectTimeout != 10*time.Second {
		t.Fatalf("source pool limits changed")
	}
	if pool.ConnConfig.Host != cfg.Host || pool.ConnConfig.User != *cfg.User || pool.ConnConfig.Password != *cfg.Password || pool.ConnConfig.Database != *cfg.Database {
		t.Fatal("opaque profile fields changed")
	}
	if pool.ConnConfig.TLSConfig != nil || len(pool.ConnConfig.Fallbacks) != 0 {
		t.Fatal("disabled TLS inherited remote fallbacks")
	}
}

func TestTLSModesMatchSourceHostnameVerificationExceptions(t *testing.T) {
	for _, tc := range []struct {
		mode                                      dbconfig.TLSMode
		verify, tunnel, override                  bool
		tls, verifyHost, chainOnly, plainFallback bool
	}{
		{dbconfig.Disabled, true, false, false, false, false, false, false},
		{dbconfig.Preferred, true, false, false, true, false, false, true},
		{dbconfig.Required, false, false, false, true, false, false, false},
		{dbconfig.Required, true, false, false, true, true, false, false},
		{dbconfig.Required, true, true, false, true, false, true, false},
		{dbconfig.Required, true, false, true, true, false, true, false},
	} {
		cfg := fixtureConfig()
		cfg.Host = "db.fixture.invalid"
		cfg.TLS.Mode = tc.mode
		cfg.TLS.Verify = tc.verify
		if tc.tunnel {
			cfg.Params["__tunnel_host"] = json.RawMessage(`"original.fixture.invalid"`)
		}
		if tc.override {
			cfg.TLS.ServerName = ptr("override.fixture.invalid")
		}
		pool, err := configForPool(cfg)
		if err != nil {
			t.Fatal(err)
		}
		wire := pool.ConnConfig.TLSConfig
		if (wire != nil) != tc.tls {
			t.Fatalf("mode %v TLS presence changed", tc.mode)
		}
		if wire != nil {
			if wire.MinVersion < tls.VersionTLS12 || (!wire.InsecureSkipVerify) != tc.verifyHost || (wire.VerifyConnection != nil) != tc.chainOnly {
				t.Fatalf("mode %v verify %v tunnel %v override %v verification mismatch", tc.mode, tc.verify, tc.tunnel, tc.override)
			}
			if wire.ServerName != cfg.Host {
				t.Fatal("source ignored server_name override must not silently change wire SNI")
			}
		}
		if (len(pool.ConnConfig.Fallbacks) == 1) != tc.plainFallback {
			t.Fatal("TLS fallback mode changed")
		}
	}
}

func TestMalformedInlineTLSMaterialsAndSourceIgnoredCA(t *testing.T) {
	cfg := fixtureConfig()
	cfg.TLS.Mode = dbconfig.Required
	cfg.TLS.Verify = true
	cfg.TLS.CACert = ptr("-----BEGIN CERTIFICATE-----\ninvalid\n-----END CERTIFICATE-----")
	if _, err := configForPool(cfg); err == nil {
		t.Fatal("invalid CA accepted")
	}
	cfg.TLS.CACert = nil
	cfg.TLS.ClientCert = ptr("not a client cert")
	cfg.TLS.ClientKey = ptr("not a private key")
	if _, err := configForPool(cfg); err == nil {
		t.Fatal("invalid client identity accepted")
	}
	cfg.TLS.ClientCert = nil
	cfg.TLS.ClientKey = nil
	for _, verify := range []bool{false, true} {
		cfg.TLS.Verify = verify
		cfg.TLS.CACert = ptr("non-PEM source text contains no certificate")
		if _, e := configForPool(cfg); e != nil {
			t.Fatalf("source accepts zero certificate PEM blocks, verify%v: %v", verify, e)
		}
	}
	cfg.TLS.Verify = false
	cfg.TLS.CACert = ptr("-----BEGIN CERTIFICATE-----\ninvalid\n-----END CERTIFICATE-----")
	if _, e := configForPool(cfg); e != nil {
		t.Fatalf("source ignores CA bytes when accepting invalid certificates: %v", e)
	}
	cfg.TLS.CACert = nil
	cfg.TLS.ClientCert = ptr("")
	cfg.TLS.ClientKey = ptr("")
	if _, e := configForPool(cfg); e != nil {
		t.Fatalf("empty source identity fields are absent: %v", e)
	}
}

func TestEnvironmentCAPrecedenceAndUnverifiedModesMatchSource(t *testing.T) {
	absent := filepath.Join(t.TempDir(), "absent-ca.pem")
	t.Setenv("PGSSLROOTCERT", absent)
	t.Setenv("PGPASSFILE", filepath.Join(t.TempDir(), "absent-passfile"))
	cfg := fixtureConfig()
	cfg.TLS.Mode = dbconfig.Required
	cfg.TLS.Verify = true
	if _, e := configForPool(cfg); e == nil {
		t.Fatal("source environment CA file error swallowed")
	}
	cfg.TLS.CACert = ptr("not PEM: source accepts zero certificate blocks")
	if _, e := configForPool(cfg); e != nil {
		t.Fatal("inline CA did not override environment path", e)
	}
	cfg.TLS.CACert = nil
	cfg.TLS.Verify = false
	if _, e := configForPool(cfg); e != nil {
		t.Fatal("unverified source mode read ignored environment CA", e)
	}
	cfg.TLS.Mode = dbconfig.Preferred
	cfg.TLS.Verify = true
	if _, e := configForPool(cfg); e != nil {
		t.Fatal("preferred source mode read ignored environment CA", e)
	}
}
