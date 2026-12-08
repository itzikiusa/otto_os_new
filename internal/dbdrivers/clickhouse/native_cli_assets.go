package clickhouse

import "otto/internal/dbdrivers/rawtransfer"

type NativeCLIAssets = rawtransfer.NativeCLIAssets
type NativeCLIAssetBinding = rawtransfer.NativeCLIAssetBinding
type NativeCLIAssetLocation = rawtransfer.NativeCLIAssetLocation

const (
	NativeCLIClientFile      = rawtransfer.NativeCLIClientFile
	NativeCLIClientOutput    = rawtransfer.NativeCLIClientOutput
	NativeCLIClientDirectory = rawtransfer.NativeCLIClientDirectory
	NativeCLIClientURL       = rawtransfer.NativeCLIClientURL
	NativeCLIServerAsset     = rawtransfer.NativeCLIServerAsset
)

var ErrNativeCLIServerAsset = rawtransfer.ErrNativeCLIServerAsset

func ValidateNativeCLIAssets(settings map[string]string, assets NativeCLIAssets) error {
	return validateNativeCLISettingsWithAssets(settings, assets)
}

func validateNativeCLISettingsWithAssets(settings map[string]string, assets NativeCLIAssets) error {
	return rawtransfer.ValidateNativeCLIAssets(settings, assets)
}
