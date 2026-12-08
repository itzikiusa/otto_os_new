package main

import (
	"context"
	"os"
	"testing"
)

func TestInstalledStartupRequiresResourcesManifestAndIgnoresMacOSData(t *testing.T) {
	f := launchFixture(t)
	legacy := installedRawJoin(installedRawParent(f.input.Executable), installedBundleManifestName)
	if err := os.WriteFile(legacy, f.input.Manifest, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareInstalledStartup(context.Background(), f.input); err == nil {
		t.Fatal("MacOS data-file fallback bypassed required Resources manifest")
	}
	resource := installedRawJoin(installedRawParent(f.input.Executable), "../Resources/"+installedBundleManifestName)
	if err := os.WriteFile(resource, f.input.Manifest, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareInstalledStartup(context.Background(), f.input); err != nil {
		t.Fatal("actual Resources manifest rejected", err)
	}
}

func TestInstalledManifestLocationPreservesRawCapturedAliases(t *testing.T) {
	for _, test := range []struct{ executable, want string }{
		{"/owned/Otto.app/Contents/MacOS/otto-desktop", "/owned/Otto.app/Contents/MacOS/../Resources/otto-bundle.json"},
		{"/owned/captured-alias/../otto-desktop", "/owned/captured-alias/../../Resources/otto-bundle.json"},
		{"/owned/alias/../Otto.app/Contents/MacOS/otto-desktop", "/owned/alias/../Otto.app/Contents/MacOS/../Resources/otto-bundle.json"},
	} {
		if got := installedBundleManifestPath(test.executable); got != test.want {
			t.Fatalf("raw manifest path=%q want %q", got, test.want)
		}
	}
}

func TestInstalledManifestResourcesAliasResolvesThroughActualFilesystem(t *testing.T) {
	f := launchFixture(t)
	macos := installedRawParent(f.input.Executable)
	if err := os.MkdirAll(macos+"/deep", 0700); err != nil {
		t.Fatal(err)
	}
	alias := f.root + "/captured-alias"
	if err := os.Symlink(macos+"/deep", alias); err != nil {
		t.Fatal(err)
	}
	input := f.input
	input.Executable = alias + "/../Otto"
	manifest := installedBundleManifestPath(input.Executable)
	if err := os.WriteFile(manifest, input.Manifest, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareInstalledStartup(context.Background(), input); err != nil {
		t.Fatal("OS-resolved captured alias did not select actual Resources manifest", err)
	}
	if _, err := os.Stat(f.root + "/Resources/" + installedBundleManifestName); !os.IsNotExist(err) {
		t.Fatal("manifest location was lexically normalized outside actual bundle", err)
	}
}
