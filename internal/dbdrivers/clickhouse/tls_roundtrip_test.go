package clickhouse

import (
	"testing"

	"otto/internal/dbconfig"
	"otto/internal/dbdrivers/model"
)

func TestTLSConfigForHonorsHTTPSNIAndRejectsHalfMTLS(t *testing.T) {
	sni := "analytics.internal"
	cfg := model.Config{
		Host: "127.0.0.1",
		Port: 8443,
		TLS:  dbconfig.TLSConfig{Mode: dbconfig.Required, Verify: true, ServerName: &sni},
	}
	tlsCfg, err := tlsConfigFor(cfg, false)
	if err != nil {
		t.Fatalf("tlsConfigFor HTTP SNI: %v", err)
	}
	if tlsCfg.ServerName != sni || tlsCfg.InsecureSkipVerify {
		t.Fatalf("expected HTTP ServerName=%q Verify=true, got ServerName=%q InsecureSkipVerify=%v", sni, tlsCfg.ServerName, tlsCfg.InsecureSkipVerify)
	}

	certOnly := "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----"
	badCfg := cfg
	badCfg.TLS.ClientCert = &certOnly
	if _, err := tlsConfigFor(badCfg, false); err == nil {
		t.Fatal("expected error when client_cert provided without client_key")
	}
}
