package main

import (
	"runtime/debug"
	"testing"
)

func TestDesktopBuildIdentityUsesExecutableWithoutDaemonImport(t *testing.T) {
	for _, c := range []struct {
		info debug.BuildInfo
		want string
	}{
		{debug.BuildInfo{Main: debug.Module{Version: "v9.8.7"}}, "v9.8.7"},
		{debug.BuildInfo{Main: debug.Module{Version: "(devel)"}, Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: "source-commit"}}}, "(devel source-commit)"},
		{debug.BuildInfo{}, "(devel)"},
	} {
		if got := desktopVersionFromBuildInfo(&c.info); got != c.want {
			t.Fatalf("version %q want %q", got, c.want)
		}
	}
}
