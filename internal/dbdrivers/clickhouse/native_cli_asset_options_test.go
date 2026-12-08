package clickhouse

import (
	"bytes"
	"context"
	"io"
	"otto/internal/dbdrivers/model"
	"strings"
	"testing"
)

func TestNativeCLIAssetOptionsCopyAndHTTPTransportAuthority(t *testing.T) {
	assets := &NativeCLIAssets{Bindings: []NativeCLIAssetBinding{{Setting: "format_template_row", Value: "/outside/workspace/row.tpl", Location: NativeCLIClientFile}}}
	copy := CopyNativeCLIAssets(assets)
	assets.Bindings[0].Value = "mutated"
	if copy.Bindings[0].Value != "/outside/workspace/row.tpl" || !NativeCLIAssetsUseHost(copy) {
		t.Fatal("accepted host authority mutated")
	}
	options := RawOptions{Settings: map[string]string{"format_template_row": copy.Bindings[0].Value}, NativeAssets: copy}
	if e := validateHTTPNativeAssets(options); e == nil {
		t.Fatal("client file authority silently sent to server transport")
	}
	copy.Bindings[0].Location = NativeCLIServerAsset
	if NativeCLIAssetsUseHost(copy) {
		t.Fatal("server binding became host grant")
	}
	if e := validateHTTPNativeAssets(options); e != nil {
		t.Fatal(e)
	}
	copy.Bindings[0].Value = "different"
	if e := validateHTTPNativeAssets(options); e == nil {
		t.Fatal("server binding mismatch accepted")
	}
}
func TestNativeCLIRequestAssetBindingsReachOnlyMatchingNativeOperation(t *testing.T) {
	d, adapter := nativeCLIUnitDriver(t)
	var input strings.Builder
	adapter.open = func(ctx context.Context, cfg model.Config, sql, id string, settings map[string]string, assets NativeCLIAssets) (*nativeCLITransferSession, error) {
		if len(assets.Bindings) != 1 || assets.Bindings[0].Value != "/outside/workspace/row.tpl" {
			t.Error("per-query asset binding lost")
		}
		var captured bytes.Buffer
		session, _ := nativeCLIUnitSession(ctx, nil, &captured, nil)
		return session, nil
	}
	_, e := d.RawImport(context.Background(), nativeCLIUnitConfig(), RawImportRequest{Table: "t", Options: RawOptions{Format: "CSVWithNames", Settings: map[string]string{"format_template_row": "/outside/workspace/row.tpl"}, NativeAssets: &NativeCLIAssets{Bindings: []NativeCLIAssetBinding{{Setting: "format_template_row", Value: "/outside/workspace/row.tpl", Location: NativeCLIClientFile}}}}}, io.NopCloser(strings.NewReader(input.String())))
	if e != nil {
		t.Fatal(e)
	}
}

func TestNativeCLIExplicitAssetMetadataNeverFallsThroughOptimizedCodec(t *testing.T) {
	options := RawOptions{Format: "Native", NativeAssets: &NativeCLIAssets{Bindings: []NativeCLIAssetBinding{{Setting: "format_template_row", Value: "/explicit/row.tpl", Location: NativeCLIClientFile}}}}
	d := &Driver{nativeCLI: &nativeCLITransfers{}, nativeFiles: &NativeFileTransferOptions{}}
	if !d.nativeCLIFileRoute(options) {
		t.Fatal("explicit asset metadata bypassed CLI validation")
	}
	if e := nativeFileTransferOptions(options); e == nil {
		t.Fatal("optimized codec ignored explicit client asset authority")
	}
}
