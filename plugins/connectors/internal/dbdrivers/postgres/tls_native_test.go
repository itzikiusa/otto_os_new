package postgres

import (
	"crypto/tls"
	"encoding/json"
	"encoding/pem"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/testwire"
)

func TestNativeTLSVerifiesDirectIdentityAndOnlySourceExceptionsSkipName(t *testing.T) {
	cert, _ := testwire.Certificate(t, "another.fixture.invalid")
	ca := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]}))
	for _, test := range []struct {
		name                                  string
		mode                                  dbconfig.TLSMode
		verify, tunnel, override, extra, want bool
	}{
		{"direct_wrong_host", dbconfig.Required, true, false, false, true, false},
		{"chain_exception_tunnel", dbconfig.Required, true, true, false, true, true},
		{"chain_exception_explicit_name", dbconfig.Required, true, false, true, true, true},
		{"chain_exception_untrusted", dbconfig.Required, true, true, false, false, false},
		{"prefer_ignores_verify", dbconfig.Preferred, true, false, false, false, true},
		{"required_no_verify", dbconfig.Required, false, false, false, false, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newWireFixture(t, func(req wireRequest) wireResult {
				if req.SQL == sqlVersion {
					return fixtureRows([]string{"version"}, []uint32{pgtype.TextOID}, []any{"16.0 private TLS fixture"})
				}
				return unsupportedFixture(req)
			})
			f.mu.Lock()
			f.tls = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}}
			f.mu.Unlock()
			cfg := f.config()
			cfg.TLS.Mode = test.mode
			cfg.TLS.Verify = test.verify
			if test.extra {
				cfg.TLS.CACert = &ca
			}
			if test.tunnel {
				cfg.Params["__tunnel_host"] = json.RawMessage(`"original.fixture.invalid"`)
			}
			if test.override {
				cfg.TLS.ServerName = ptr("another.fixture.invalid")
			}
			d := newFixtureDriver(t)
			ctx := fixtureContext(t)
			defer d.Close(ctx, cfg.CacheKey())
			result, e := d.Test(ctx, cfg)
			if e != nil || result.OK != test.want {
				t.Fatalf("native TLS result %+v error%v", result, e)
			}
		})
	}
}
