package clickhouse

import (
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"net/url"
	"strings"
	"testing"
)

func TestNativeCLIDiagnosticRedactsExplicitRegistryCredentialRepresentations(t *testing.T) {
	cfg := nativeCLIUnitConfig()
	password := "db<&>password"
	cfg.Password = &password
	registry := "https://alice:registry%40secret@registry.example.test/subjects?token=private-query-token"
	assets := NativeCLIAssets{Bindings: []NativeCLIAssetBinding{{Setting: "format_avro_schema_registry_url", Value: registry, Location: NativeCLIClientURL}}}
	var escaped bytes.Buffer
	_ = xml.EscapeText(&escaped, []byte(password))
	secretVariants := []string{registry, "registry@secret", "alice:registry%40secret", base64.StdEncoding.EncodeToString([]byte("alice:registry@secret")), "private-query-token", password, escaped.String(), url.QueryEscape(password), url.QueryEscape(registry)}
	raw := "Code: 401 from registry.example.test; " + strings.Join(secretVariants, " / ")
	got := redactNativeCLIDiagnostic([]byte(raw), cfg, assets)
	for _, secret := range secretVariants {
		if strings.Contains(got, secret) {
			t.Fatal("credential representation escaped diagnostic boundary")
		}
	}
	if !strings.Contains(got, "Code: 401") || !strings.Contains(got, "registry.example.test") || !strings.Contains(got, "[redacted]") {
		t.Fatal("nonsecret diagnostic context lost", got)
	}
	if cfg.Password == nil || *cfg.Password != password || assets.Bindings[0].Value != registry {
		t.Fatal("redaction mutated source authority")
	}
}
func TestNativeCLIDiagnosticPreservesOrdinaryErrorsWithoutAssetCredentials(t *testing.T) {
	raw := "Code: 27, invalid CSV near column amount; check the selected format"
	if got := redactNativeCLIDiagnostic([]byte(raw), nativeCLIUnitConfig(), NativeCLIAssets{}); got != raw {
		t.Fatal(got)
	}
	// Paths carry explicit host authority but are not registry credential values.
	assets := NativeCLIAssets{Bindings: []NativeCLIAssetBinding{{Setting: "format_schema", Value: "/outside/workspace/events.proto:Event", Location: NativeCLIClientFile}}}
	if got := redactNativeCLIDiagnostic([]byte(raw), nativeCLIUnitConfig(), assets); got != raw {
		t.Fatal(got)
	}
}

func TestNativeCLIDiagnosticFullCredentialPrecedesOverlappingDatabasePassword(t *testing.T) {
	cfg := nativeCLIUnitConfig()
	password := "registry"
	cfg.Password = &password
	value := "https://alice:registry%40secret@registry.example.test/path"
	assets := NativeCLIAssets{Bindings: []NativeCLIAssetBinding{{Setting: "format_avro_schema_registry_url", Value: value, Location: NativeCLIClientURL}}}
	got := redactNativeCLIDiagnostic([]byte(value), cfg, assets)
	if strings.Contains(got, "secret") || strings.Contains(got, "alice:") {
		t.Fatal("short DB password prevented full registry credential match", got)
	}
}

func TestNativeCLIDiagnosticShortCredentialsDoNotRewriteMarkers(t *testing.T) {
	cfg := nativeCLIUnitConfig()
	password := "a"
	cfg.Password = &password
	value := "https://registry.example.test/schema?token=r"
	assets := NativeCLIAssets{Bindings: []NativeCLIAssetBinding{{Setting: "format_avro_schema_registry_url", Value: value, Location: NativeCLIClientURL}}}
	if got := redactNativeCLIDiagnostic([]byte(value), cfg, assets); got != "[redacted]" {
		t.Fatal("replacement marker was rescanned by a shorter credential", len(got))
	}
}

func TestNativeCLIDiagnosticRedactionOutputBoundedByOriginalInput(t *testing.T) {
	cfg := nativeCLIUnitConfig()
	value := "https://registry.example.test/schema?a=r&b=e&c=d&d=a&e=c&f=t&g=%5B&h=%5D"
	assets := NativeCLIAssets{Bindings: []NativeCLIAssetBinding{{Setting: "format_avro_schema_registry_url", Value: value, Location: NativeCLIClientURL}}}
	// A small original input falsifies amplification without making RED allocate
	// the production64KiB input's potentially huge recursive replacement output.
	raw := strings.Repeat("r", 128)
	got := redactNativeCLIDiagnostic([]byte(raw), cfg, assets)
	if len(got) > len(raw)*len("[redacted]") {
		t.Fatal("redaction expanded beyond one replacement per original byte", len(got))
	}
	if got != strings.Repeat("[redacted]", len(raw)) {
		t.Fatal("output is not original-input-only redaction", len(got))
	}
}

func TestNativeCLIDiagnosticOverlappingOriginalCredentialsUseLongestMatch(t *testing.T) {
	cfg := nativeCLIUnitConfig()
	password := "ab"
	cfg.Password = &password
	value := "https://registry.example.test/schema?token=abcd"
	assets := NativeCLIAssets{Bindings: []NativeCLIAssetBinding{{Setting: "format_avro_schema_registry_url", Value: value, Location: NativeCLIClientURL}}}
	if got := redactNativeCLIDiagnostic([]byte("abcd ab"), cfg, assets); got != "[redacted] [redacted]" {
		t.Fatal("long original credential partially redacted", got)
	}
}
