package dbconfig

import (
	"encoding/json"
	"testing"

	"otto/internal/connectionsrepo"
)

func TestParseTCPVsTLSRoundTripAndSecureShorthandVerifyDefault(t *testing.T) {
	tcpConn := connectionsrepo.Connection{
		ID:     "conn-tcp-1",
		Name:   "CH Native 9440 Default",
		Kind:   "clickhouse",
		Params: json.RawMessage(`{"host":"ch.internal","port":9440,"user":"default"}`),
	}
	tcpParsed, err := Parse(tcpConn, nil)
	if err != nil {
		t.Fatalf("parse TCP: %v", err)
	}
	if tcpParsed.Config.TLS.Mode != Disabled || !tcpParsed.Config.TLS.Verify {
		t.Fatalf("expected Disabled + Verify=true default, got %+v", tcpParsed.Config.TLS)
	}

	secConn := connectionsrepo.Connection{
		ID:     "conn-sec-1",
		Name:   "CH Secure Shorthand",
		Kind:   "clickhouse",
		Params: json.RawMessage(`{"host":"ch.internal","port":8443,"secure":true}`),
	}
	secParsed, err := Parse(secConn, nil)
	if err != nil {
		t.Fatalf("parse secure=true: %v", err)
	}
	if secParsed.Config.TLS.Mode != Required || !secParsed.Config.TLS.Verify {
		t.Fatalf("expected secure=true -> Required + Verify=true, got %+v", secParsed.Config.TLS)
	}

	tlsConn := connectionsrepo.Connection{
		ID:     "conn-tls-1",
		Name:   "CH Explicit TLS",
		Kind:   "clickhouse",
		Params: json.RawMessage(`{"host":"ch.internal","port":8443,"tls":{"mode":"required","verify":false,"server_name":"sni.internal","client_cert":"CERT","client_key":"KEY"}}`),
	}
	tlsParsed, err := Parse(tlsConn, nil)
	if err != nil {
		t.Fatalf("parse explicit tls: %v", err)
	}
	if tlsParsed.Config.TLS.Mode != Required || tlsParsed.Config.TLS.Verify ||
		tlsParsed.Config.TLS.ServerName == nil || *tlsParsed.Config.TLS.ServerName != "sni.internal" ||
		tlsParsed.Config.TLS.ClientCert == nil || *tlsParsed.Config.TLS.ClientCert != "CERT" ||
		tlsParsed.Config.TLS.ClientKey == nil || *tlsParsed.Config.TLS.ClientKey != "KEY" {
		t.Fatalf("unexpected explicit TLS parse: %+v", tlsParsed.Config.TLS)
	}
}
