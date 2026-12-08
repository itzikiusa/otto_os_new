package browserlive

import "fmt"

// LaunchSpec carries paths selected by the process owner. ChromeArgs never
// starts a child or opens the paths.
type LaunchSpec struct {
	Binary      string
	Build       ChromeBuild
	Headed      bool
	UserDataDir string
	Viewport    Viewport
	ExtraArgs   []string
	LogPath     string
}

const DisabledFeatures = "Translate,OptimizationHints,MediaRouter,DialMediaRouteProvider,AutofillServerCommunication,CertificateTransparencyComponentUpdater,InterestFeedContentSuggestions,PrivacySandboxSettings4,CalculateNativeWinOcclusion,HttpsUpgrades,ProcessPerSiteUpToMainFrameThreshold"

func ChromeArgs(spec LaunchSpec) []string {
	v := spec.Viewport.Clamped()
	a := []string{
		"--remote-debugging-pipe",
		"--user-data-dir=" + spec.UserDataDir,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-networking",
		"--disable-component-update",
		"--disable-sync",
		"--disable-extensions",
		"--disable-default-apps",
		"--disable-breakpad",
		"--disable-client-side-phishing-detection",
		"--disable-domain-reliability",
		"--disable-hang-monitor",
		"--disable-ipc-flooding-protection",
		"--disable-background-timer-throttling",
		"--disable-backgrounding-occluded-windows",
		"--disable-renderer-backgrounding",
		"--metrics-recording-only",
		"--no-service-autorun",
		"--password-store=basic",
		"--use-mock-keychain",
		"--mute-audio",
		"--force-color-profile=srgb",
		"--force-webrtc-ip-handling-policy=disable_non_proxied_udp",
		"--webrtc-ip-handling-policy=disable_non_proxied_udp",
		"--disable-features=" + DisabledFeatures,
		fmt.Sprintf("--window-size=%d,%d", v.Width, v.Height),
	}
	if spec.Build == Chrome && !spec.Headed {
		a = append(a, "--headless=new")
	}
	a = append(a, spec.ExtraArgs...)
	return append(a, "about:blank")
}
