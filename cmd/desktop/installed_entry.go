package main

import "strings"

type desktopEntryMode uint8

const (
	desktopEntryInstalled desktopEntryMode = iota
	desktopEntryDevelopment
)

// isMacOSLaunchPSNArg matches the Process Serial Number flag macOS
// LaunchServices passes to bundled .app executables (-psn_<high>_<low>).
func isMacOSLaunchPSNArg(arg string) bool {
	rest, ok := strings.CutPrefix(arg, "-psn_")
	if !ok {
		return false
	}
	high, low, ok := strings.Cut(rest, "_")
	if !ok || high == "" || low == "" {
		return false
	}
	for i := 0; i < len(high); i++ {
		if high[i] < '0' || high[i] > '9' {
			return false
		}
	}
	for i := 0; i < len(low); i++ {
		if low[i] < '0' || low[i] > '9' {
			return false
		}
	}
	return true
}

// Consume the optional leading LaunchServices token. The remaining arguments
// belong to explicit development mode, including values that look like a PSN.
func selectDesktopEntry(args []string) (desktopEntryMode, []string) {
	if len(args) > 0 && isMacOSLaunchPSNArg(args[0]) {
		args = args[1:]
	}
	if len(args) == 0 {
		return desktopEntryInstalled, nil
	}
	return desktopEntryDevelopment, append([]string(nil), args...)
}
