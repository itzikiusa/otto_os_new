package apiclient

import (
	"otto/internal/dbdrivers/tlsroots"
	"reflect"
	"testing"
)

func TestStreamWebSocketSourceUsesMozillaOnlyAndVerifiedIdentity(t *testing.T) {
	cfg, err := streamTLSConfig("owned.invalid")
	if err != nil {
		t.Fatal(err)
	}
	expected, err := tlsroots.Pool(nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RootCAs == nil || !reflect.DeepEqual(cfg.RootCAs.Subjects(), expected.Subjects()) {
		t.Fatal("source tungstenite webpki roots not retained")
	}
	if cfg.ServerName != "owned.invalid" || cfg.InsecureSkipVerify {
		t.Fatal("identity verification lost", cfg.ServerName, cfg.InsecureSkipVerify)
	}
}
