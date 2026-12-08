package clickhouse

import (
	"errors"

	"otto/internal/dbdrivers/rawtransfer"
)

func CopyNativeCLIAssets(assets *NativeCLIAssets) *NativeCLIAssets {
	return rawtransfer.CopyNativeCLIAssets(assets)
}

func NativeCLIAssetsUseHost(assets *NativeCLIAssets) bool {
	return rawtransfer.NativeCLIAssetsUseHost(assets)
}

func validateHTTPNativeAssets(options RawOptions) error {
	if options.NativeAssets == nil {
		return nil
	}
	seen := map[string]bool{}
	for _, a := range options.NativeAssets.Bindings {
		if a.Location != NativeCLIServerAsset {
			return errors.New("clickhouse: explicitly selected client assets require native client transport")
		}
		if value, ok := options.Settings[a.Setting]; !ok || value != a.Value || seen[a.Setting] {
			return errors.New("clickhouse: server asset binding does not match setting")
		}
		seen[a.Setting] = true
	}
	return nil
}
