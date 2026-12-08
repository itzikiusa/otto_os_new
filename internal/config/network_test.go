package config

import (
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSourceNetworkListenerRequiresExplicitBooleanOptIn(t *testing.T) {
	for _, raw := range []string{"", `null`, `false`, `[]`, `"on"`, `{}`, `{"enabled":false}`, `{"enabled":1}`, `{"enabled":"true"}`, `{"Enabled":true}`} {
		v, e := NetworkListenerFromSetting(json.RawMessage(raw), 17700)
		if e != nil || v.Enabled || v.Port != 17700 {
			t.Fatalf("%q: %+v %v", raw, v, e)
		}
	}
	for _, raw := range []string{`{"enabled":true}`, `{"enabled":false,"enabled":true}`, `{"enabled":true,"unknown":{"x":1}}`} {
		v, e := NetworkListenerFromSetting(json.RawMessage(raw), 17700)
		if e != nil || !v.Enabled || v.Port != 17700 || v.Address() != "0.0.0.0:17700" {
			t.Fatalf("%q: %+v %v", raw, v, e)
		}
	}
}

func TestSourceNetworkListenerPortValueKindsAndFallback(t *testing.T) {
	for raw, want := range map[string]uint16{
		`0`: 0, `1`: 1, `65535`: 65535, `65536`: 17700, `-1`: 17700,
		`-0`: 17700, `1.0`: 17700, `1e0`: 17700, `"7799"`: 17700,
		`null`: 17700, `true`: 17700, `18446744073709551615`: 17700,
	} {
		v, e := NetworkListenerFromSetting(json.RawMessage(`{"enabled":true,"port":`+raw+`}`), 17700)
		if e != nil || !v.Enabled || v.Port != want {
			t.Fatalf("%s: %+v %v want %d", raw, v, e, want)
		}
	}
	v, e := NetworkListenerFromSetting(json.RawMessage(`{"enabled":true,"port":7799,"port":7800}`), 0)
	if e != nil || v.Port != 7800 {
		t.Fatal(v, e)
	}
	// Invalid Settings JSON is a repository read error, not implicit opt-in.
	for _, raw := range []string{`{`, `{"enabled":true,"unknown":1e400}`, `{"enabled":true,"unknown":"\ud800"}`} {
		v, e := NetworkListenerFromSetting(json.RawMessage(raw), 17700)
		if e == nil || v.Enabled {
			t.Fatalf("invalid Value accepted: %s %+v %v", raw, v, e)
		}
	}
}

func TestSourceNetworkTLSFilesPlanIsInertAndRegeneratesEitherMissingFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "not-created")
	cfg := Config{DataDir: dir, Port: 17700, Host: "127.0.0.1"}
	p := cfg.NetworkTLSFiles()
	if p.CertPath != filepath.Join(dir, "tls", "cert.pem") || p.KeyPath != filepath.Join(dir, "tls", "key.pem") || p.KeyMode != 0600 {
		t.Fatal(p)
	}
	if !reflect.DeepEqual(p.SubjectAlternativeNames, []string{"localhost", "otto.local", "127.0.0.1"}) {
		t.Fatal(p.SubjectAlternativeNames)
	}
	for _, present := range [][2]bool{{false, false}, {true, false}, {false, true}} {
		if !p.NeedsGeneration(present[0], present[1]) {
			t.Fatal("source replaces pair if either is missing", present)
		}
	}
	if p.NeedsGeneration(true, true) {
		t.Fatal("existing pair must load as-is; malformed pair cannot silently regenerate")
	}
	p.SubjectAlternativeNames[0] = "changed"
	if cfg.NetworkTLSFiles().SubjectAlternativeNames[0] != "localhost" {
		t.Fatal("shared mutable SAN configuration")
	}
	if _, e := os.Stat(dir); !os.IsNotExist(e) {
		t.Fatalf("configuration created files: %v", e)
	}
	if cfg.Host != "127.0.0.1" {
		t.Fatal("LAN plan changed primary host")
	}
}

func TestSourceNetworkCertificateFingerprintUsesFirstPEMCertificate(t *testing.T) {
	const want = "ba:78:16:bf:8f:01:cf:ea:41:41:40:de:5d:ae:22:23:b0:03:61:a3:96:17:7a:9c:b4:10:ff:61:f2:00:15:ad"
	if v := CertificateFingerprint([]byte("abc")); v != want {
		t.Fatal(v)
	}
	first := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("abc")})
	second := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("second")})
	key := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("not-a-key")})
	if got, ok := PEMCertificateFingerprint(append(append(key, first...), second...)); !ok || got != want {
		t.Fatal(got, ok)
	}
	if got, ok := PEMCertificateFingerprint(key); ok || got != "" {
		t.Fatal("noncertificate block fingerprinted", got, ok)
	}
}
