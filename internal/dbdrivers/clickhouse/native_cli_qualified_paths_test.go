package clickhouse

import (
	"otto/internal/dbconfig"
	"testing"
)

func TestNativeCLIQualifiedSecurityPathsRequireActualTLSQualification(t *testing.T) {
	adapter := &nativeCLITransfers{options: NativeCLITransferOptions{TLSQualified: true, ManagedReadonlyQualified: true}}
	cfg := nativeCLIUnitConfig()
	if !adapter.connectionEligible(cfg) {
		t.Fatal("proved plaintext native connection unavailable")
	}
	cfg.TLS.Mode = dbconfig.Required
	if !adapter.connectionEligible(cfg) {
		t.Fatal("proved explicit required TLS unavailable")
	}
	cfg.TLS.Mode = dbconfig.Preferred
	if !adapter.connectionEligible(cfg) {
		t.Fatal("qualified preferred TLS unavailable")
	}
	cfg.TLS.Mode = dbconfig.Disabled
	cfg.Port = 19440
	if !adapter.connectionEligible(cfg) {
		t.Fatal("qualified inferred TLS unavailable")
	}
	cfg.TLS.Mode = dbconfig.Required
	if !adapter.connectionEligible(cfg) {
		t.Fatal("explicit required selection lost at secure-port value")
	}
	adapter.options.TLSQualified = false
	for _, mode := range []dbconfig.TLSMode{dbconfig.Required, dbconfig.Preferred, dbconfig.Disabled} {
		cfg.TLS.Mode = mode
		if adapter.connectionEligible(cfg) {
			t.Fatalf("missing actual TLS qualification ignored for %v", mode)
		}
	}
}
