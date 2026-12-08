package dbconfig

import (
	"encoding/json"
	"fmt"
	"otto/internal/connectionsrepo"
	"strings"
	"testing"
)

func TestParseTLSClientKeyRefAndPositionalParity(t *testing.T) {
	conn := connectionsrepo.Connection{
		ID:     "conn-mtls-ref",
		Name:   "ClickHouse mTLS Ref",
		Kind:   connectionsrepo.Clickhouse,
		Params: json.RawMessage(`{"host":"ch.internal","port":8443,"tls":{"mode":"required","verify":true,"ca_cert":"CA","client_cert":"CERT","client_key_ref":"conn-mtls-ref-tls-client-key","has_client_key":true,"server_name":"sni.internal"}}`),
	}
	parsed, err := Parse(conn, nil)
	if err != nil {
		t.Fatalf("Parse with client_key_ref failed: %v", err)
	}
	if parsed.Config.TLS.ClientKey != nil {
		t.Fatalf("expected nil inline ClientKey, got %q", *parsed.Config.TLS.ClientKey)
	}
	if parsed.Config.TLS.ClientKeyRef == nil || *parsed.Config.TLS.ClientKeyRef != "conn-mtls-ref-tls-client-key" {
		t.Fatalf("expected ClientKeyRef preserved, got %+v", parsed.Config.TLS.ClientKeyRef)
	}
	if strings.Contains(fmt.Sprintf("%+v", parsed.Config), "conn-mtls-ref-tls-client-key") {
		t.Fatalf("ResolvedConfig debug output exposed TLS client_key_ref: %s", parsed.Config.String())
	}

	// Positional array TLS layout must remain 100% compatible.
	positional := connectionsrepo.Connection{
		ID:     "conn-pos",
		Name:   "Positional",
		Kind:   connectionsrepo.Postgres,
		Params: json.RawMessage(`{"host":"pg.internal","tls":["required",true,"CA","CERT","INLINE-KEY","pg.sni"]}`),
	}
	posParsed, err := Parse(positional, nil)
	if err != nil {
		t.Fatalf("positional TLS parse failed: %v", err)
	}
	if posParsed.Config.TLS.ClientKey == nil || *posParsed.Config.TLS.ClientKey != "INLINE-KEY" || posParsed.Config.TLS.ClientKeyRef != nil {
		t.Fatalf("unexpected positional TLS parse: %+v", posParsed.Config.TLS)
	}
}
