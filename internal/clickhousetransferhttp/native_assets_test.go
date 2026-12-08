package clickhousetransferhttp

import (
	"otto/internal/dbdrivers/clickhouse"
	"testing"
)

func TestNativeCLIAssetDTOPreservesExplicitExternalPerRequestSelection(t *testing.T) {
	raw := []byte(`{"database":"app","table":"events","format":"Template","settings":{"format_template_row":"/outside/workspace/row.tpl"},"native_assets":{"bindings":[{"setting":"format_template_row","value":"/outside/workspace/row.tpl","location":"client-file"}]},"source":{"kind":"upload"},"confirm_write":true}`)
	q, e := decodeBytes(raw)
	if e != nil {
		t.Fatal(e)
	}
	if e = q.validate(true); e != nil {
		t.Fatal(e)
	}
	request := q.importRequest()
	if request.Options.NativeAssets == nil || len(request.Options.NativeAssets.Bindings) != 1 || request.Options.NativeAssets.Bindings[0].Value != "/outside/workspace/row.tpl" {
		t.Fatal("per-request binding omitted", request.Options.NativeAssets)
	}
	q.NativeAssets.Bindings[0].Value = "mutated"
	if request.Options.NativeAssets.Bindings[0].Value != "/outside/workspace/row.tpl" {
		t.Fatal("accepted request aliases mutable DTO binding")
	}
}
func TestNativeCLIAssetDTOStrictNestedKeysAndSettingTypes(t *testing.T) {
	for _, raw := range []string{
		`{"database":"app","format":"Template","native_assets":{"Bindings":[]}}`,
		`{"database":"app","format":"Template","native_assets":{"bindings":[{"setting":"format_template_row","value":"/x","location":"client-file","extra":"not-admitted"}]}}`,
		`{"database":"app","format":"Template","native_assets":{"bindings":[{"setting":1,"value":"/x","location":"client-file"}]}}`,
		`{"database":"app","format":"Template","native_assets":{"bindings":[{"setting":"format_template_row","value":"/x"}]}}`,
	} {
		if _, e := decodeBytes([]byte(raw)); e == nil {
			t.Fatal("malformed or unknown asset field accepted", raw)
		}
	}
}
func TestNativeCLIAssetDTOMismatchRefusedButServerLocationPreserved(t *testing.T) {
	q := Request{Database: "app", Table: "events", Format: "Template", Source: &Endpoint{Kind: "upload"}, Settings: map[string]string{"format_template_row": "/selected/a.tpl"}, NativeAssets: &clickhouse.NativeCLIAssets{Bindings: []clickhouse.NativeCLIAssetBinding{{Setting: "format_template_row", Value: "/unselected/b.tpl", Location: clickhouse.NativeCLIClientFile}}}}
	if e := q.validate(true); e == nil {
		t.Fatal("mismatched selection accepted")
	}
	q.NativeAssets.Bindings[0].Value = q.Settings["format_template_row"]
	q.NativeAssets.Bindings[0].Location = clickhouse.NativeCLIServerAsset
	if e := q.validate(true); e != nil {
		t.Fatal("explicit server-side metadata lost", e)
	}
	if q.importRequest().Options.NativeAssets.Bindings[0].Location != clickhouse.NativeCLIServerAsset {
		t.Fatal("server binding reinterpreted locally")
	}
}
