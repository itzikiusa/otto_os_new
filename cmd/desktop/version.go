package main

import "runtime/debug"

// Installed launches use their captured bundle manifest instead. Explicit
// development launches retain the executable's own Go build identity without
// importing or asking the daemon for a version.
func desktopBuildVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "(devel)"
	}
	return desktopVersionFromBuildInfo(info)
}
func desktopVersionFromBuildInfo(info *debug.BuildInfo) string {
	if info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	for _, setting := range info.Settings {
		if setting.Key == "vcs.revision" && setting.Value != "" {
			return "(devel " + setting.Value + ")"
		}
	}
	return "(devel)"
}
