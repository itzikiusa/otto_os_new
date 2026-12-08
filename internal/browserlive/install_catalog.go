package browserlive

// Current Stable CfT metadata was checked against the official channel manifest
// at 2026-10-24T22:16:21.275Z. The host coordinator independently downloaded both
// official archives, counted their bytes and computed these SHA256 values; see
// reports/local/browser-cft-current-stable-assets.json. Selection does not fetch
// or start Chromium: installation remains an explicit user action.
const CFTVersion = "156.0.8078.47"
const CFTMetadataURL = "https://googlechromelabs.github.io/chrome-for-testing/last-known-good-versions-with-downloads.json"
const CFTMetadataTimestamp = "2026-10-24T22:16:21.275Z"
const CFTMetadataSHA256 = "003c8ab4ab7100edd6ad2a288f6a0181b646d2aae618c26a5f898eb9f30d88e9"

// Return values rather than a mutable shared slice: one caller cannot replace
// the integrity metadata used by the installer or another status request.
func VerifiedStablePins() []Pin {
	return []Pin{
		{Build: Chrome, Platform: "mac-arm64", Version: CFTVersion, URL: "https://storage.googleapis.com/chrome-for-testing-public/156.0.8078.47/mac-arm64/chrome-mac-arm64.zip", SHA256: "ad7f2b49a4dc679af286b1b1b386670d93ca7868079f69012d21ba0ac8293df3", Size: 194932023, Exe: "chrome-mac-arm64/Google Chrome for Testing.app/Contents/MacOS/Google Chrome for Testing", Label: "Chrome for Testing — full browser (~195 MB)"},
		{Build: ChromeHeadlessShell, Platform: "mac-arm64", Version: CFTVersion, URL: "https://storage.googleapis.com/chrome-for-testing-public/156.0.8078.47/mac-arm64/chrome-headless-shell-mac-arm64.zip", SHA256: "2fd1c09a3e1ebde9e69e6aba92f1dd3f21ad247b55d9bf66e39213ff4205436d", Size: 103927850, Exe: "chrome-headless-shell-mac-arm64/chrome-headless-shell", Label: "Chrome Headless Shell — lighter, headless only (~104 MB)"},
	}
}
func PinFor(build ChromeBuild, platform string) (Pin, bool) {
	for _, pin := range VerifiedStablePins() {
		if pin.Build == build && pin.Platform == platform {
			return pin, true
		}
	}
	return Pin{}, false
}
