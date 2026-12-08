package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/desktop/bridge"
	"otto/internal/meta"
)

func buildSeedBundleFixture(t *testing.T, preset string, slugs []string, version string) (appDir string, manifestBody []byte, buildBody []byte, abiBody []byte) {
	t.Helper()
	appDir = filepath.Join(t.TempDir(), "Otto.app")
	resources := filepath.Join(appDir, "Contents", "Resources")
	seedDir := filepath.Join(resources, "first-party-seed")
	if err := os.MkdirAll(seedDir, 0700); err != nil {
		t.Fatal(err)
	}
	abiBody = []byte(`{"schema":1,"abi":"wails-test"}`)
	if err := os.WriteFile(filepath.Join(resources, "otto-installed-plugin-abi.json"), abiBody, 0600); err != nil {
		t.Fatal(err)
	}
	abiSHA := digest(abiBody)

	build := seedHostBuildReceipt{
		Schema:          1,
		AppVersion:      version,
		HostUIAbiSHA256: abiSHA,
		PayloadSHA256: map[string]string{
			"ottod":        digest([]byte("ottod-payload")),
			"desktop":      digest([]byte("desktop-payload")),
			"otto-catalog": digest([]byte("catalog-payload")),
		},
	}
	var err error
	buildBody, err = json.Marshal(build)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(resources, "otto-host-build.json"), buildBody, 0600); err != nil {
		t.Fatal(err)
	}

	seeds := make(map[string]seedArchiveRecord, len(slugs))
	for i := range slugs {
		slug := slugs[i]
		archiveName := expectedSeedArchive(slug)
		payload := []byte("archive-bytes-" + slug)
		if err := os.WriteFile(filepath.Join(seedDir, archiveName), payload, 0600); err != nil {
			t.Fatal(err)
		}
		seeds[slug] = seedArchiveRecord{
			Archive: archiveName,
			SHA256:  digest(payload),
			Bytes:   uint64(len(payload)),
			Tag:     "v1.2.3",
			Commit:  strings.Repeat("a", 40),
		}
	}
	manifest := seedDistributionManifest{
		Schema:          1,
		AppVersion:      version,
		BundleID:        defaultSeedBundleID,
		BuildSHA256:     digest(buildBody),
		HostUIAbiSHA256: abiSHA,
		Platform:        expectedSeedPlatform,
		MinimumMacOS:    expectedSeedMinMacOS,
		Preset:          preset,
		Seeds:           seeds,
	}
	manifestBody, err = json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seedDir, "distribution.json"), manifestBody, 0600); err != nil {
		t.Fatal(err)
	}
	return appDir, manifestBody, buildBody, abiBody
}

func supervisorArtifactFixture(t *testing.T, withCatalog bool) (artifacts []Artifact, catalogSHA string) {
	t.Helper()
	dir := t.TempDir()
	makeFile := func(rel string, body []byte, mode os.FileMode) Artifact {
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, body, mode); err != nil {
			t.Fatal(err)
		}
		return Artifact{Source: full, Path: rel, SHA256: digest(body), Mode: mode}
	}
	artifacts = []Artifact{
		makeFile("ottod", []byte("daemon-bin"), 0755),
		makeFile("otto-sql-ast", []byte("sql-bin"), 0755),
		makeFile("ui/index.html", []byte("<html></html>"), 0644),
	}
	if withCatalog {
		cat := makeFile("otto-catalog", []byte("catalog-bin"), 0755)
		artifacts = append(artifacts, cat)
		catalogSHA = cat.SHA256
	}
	return artifacts, catalogSHA
}

func TestStageDistributionSeedBasicFullNeutralAndPlistInjection(t *testing.T) {
	t.Run("neutral bundle omits seed cleanly", func(t *testing.T) {
		appDir := filepath.Join(t.TempDir(), "Otto.app")
		if err := os.MkdirAll(filepath.Join(appDir, "Contents", "Resources"), 0700); err != nil {
			t.Fatal(err)
		}
		profile := t.TempDir()
		seed, err := StageDistributionSeed(StageDistributionSeedOptions{
			AppBundleDir: appDir,
			ProfileDir:   profile,
			AppVersion:   "0.7.11",
			VerifyBundle: func(string) error { return nil },
		})
		if err != nil || seed != nil {
			t.Fatalf("expected (nil, nil) for neutral bundle, got (%+v, %v)", seed, err)
		}
	})

	t.Run("basic capsule stages idempotently and populates launchd plist", func(t *testing.T) {
		appDir, manifestBody, buildBody, abiBody := buildSeedBundleFixture(t, "basic", []string{"agents", "threads"}, "0.7.11")
		profile := t.TempDir()
		opts := StageDistributionSeedOptions{
			AppBundleDir: appDir,
			ProfileDir:   profile,
			AppVersion:   "0.7.11",
			VerifyBundle: func(string) error { return nil },
		}
		seed, err := StageDistributionSeed(opts)
		if err != nil || seed == nil {
			t.Fatalf("stage basic capsule failed: seed=%+v err=%v", seed, err)
		}
		if seed.ManifestSHA256 != digest(manifestBody) || seed.BuildSHA256 != digest(buildBody) || seed.HostUIAbiSHA256 != digest(abiBody) {
			t.Fatalf("unexpected staged digests: %+v", seed)
		}
		info, err := os.Stat(filepath.Join(seed.Directory, "distribution.json"))
		if err != nil || info.Mode().Perm() != 0400 {
			t.Fatalf("expected 0400 staged distribution.json, info=%v err=%v", info, err)
		}

		// Second call reuses verified cached capsule idempotently.
		again, err := StageDistributionSeed(opts)
		if err != nil || again == nil || *again != *seed {
			t.Fatalf("idempotent reuse failed: got=%+v err=%v", again, err)
		}

		// Verify launchd plist contains managed catalog + all 4 seed env vars.
		artifacts, catalogSHA := supervisorArtifactFixture(t, true)
		root := t.TempDir()
		svc, err := New(context.Background(), Options{
			Home:             root,
			DataDir:          profile,
			LogDir:           filepath.Join(root, "logs"),
			Label:            "com.otto.test.seed",
			APIOrigin:        "http://127.0.0.1:17700",
			AppVersion:       "0.7.11",
			UID:              501,
			Artifacts:        artifacts,
			DistributionSeed: seed,
			LookupEnv:        func(string) (string, bool) { return "", false },
			Commands: CommandRunnerFunc(func(context.Context, ...string) (CommandResult, error) {
				return CommandResult{Success: true}, nil
			}),
			Publish: func(context.Context, bridge.DaemonReport) error { return nil },
		})
		if err != nil {
			t.Fatalf("supervisor New failed: %v", err)
		}
		defer func() { _ = svc.Close(context.Background()) }()

		genDir := filepath.Join(profile, "bin", "versions", svc.set.id)
		plistBytes, err := svc.plist(genDir)
		if err != nil {
			t.Fatalf("render plist failed: %v", err)
		}
		plist := string(plistBytes)
		for _, want := range []string{
			"<key>" + envDesktopFirstPartyPluginDir + "</key><string>" + rawJoin(profile, "first-party-plugins") + "</string>",
			"<key>" + envDesktopFirstPartyCatalogBin + "</key><string>" + filepath.Join(genDir, "otto-catalog") + "</string>",
			"<key>" + envDesktopFirstPartyCatalogSHA + "</key><string>" + catalogSHA + "</string>",
			"<key>" + envDesktopFirstPartySeedDir + "</key><string>" + seed.Directory + "</string>",
			"<key>" + envDesktopFirstPartySeedManifestSHA + "</key><string>" + seed.ManifestSHA256 + "</string>",
			"<key>" + envDesktopFirstPartySeedBuildSHA + "</key><string>" + seed.BuildSHA256 + "</string>",
			"<key>" + envDesktopFirstPartySeedUIABISHA + "</key><string>" + seed.HostUIAbiSHA256 + "</string>",
		} {
			if !strings.Contains(plist, want) {
				t.Fatalf("plist missing expected entry %q\n%s", want, plist)
			}
		}

		// Admin override must omit all 4 release seed env vars cleanly.
		for _, overrideKey := range []string{envFirstPartyPluginDir, envFirstPartyCatalogBin} {
			svcOverride, err := New(context.Background(), Options{
				Home:             root,
				DataDir:          profile,
				LogDir:           filepath.Join(root, "logs"),
				Label:            "com.otto.test.override." + overrideKey,
				APIOrigin:        "http://127.0.0.1:17700",
				AppVersion:       "0.7.11",
				UID:              501,
				Artifacts:        artifacts,
				DistributionSeed: seed,
				LookupEnv: func(k string) (string, bool) {
					if k == overrideKey {
						return "/tmp/admin-override", true
					}
					return "", false
				},
				Commands: CommandRunnerFunc(func(context.Context, ...string) (CommandResult, error) {
					return CommandResult{Success: true}, nil
				}),
				Publish: func(context.Context, bridge.DaemonReport) error { return nil },
			})
			if err != nil {
				t.Fatalf("supervisor New with override %s failed: %v", overrideKey, err)
			}
			overridePlist, err := svcOverride.plist(genDir)
			_ = svcOverride.Close(context.Background())
			if err != nil {
				t.Fatalf("render override plist failed: %v", err)
			}
			if strings.Contains(string(overridePlist), envDesktopFirstPartySeedDir) {
				t.Fatalf("override %s must omit release seed env vars", overrideKey)
			}
		}
	})

	t.Run("full capsule stages all 21 canonical plugins including home ui archive", func(t *testing.T) {
		appDir, _, _, _ := buildSeedBundleFixture(t, "full", meta.CanonicalFirstPartySlugs(), "0.7.11")
		profile := t.TempDir()
		seed, err := StageDistributionSeed(StageDistributionSeedOptions{
			AppBundleDir: appDir,
			ProfileDir:   profile,
			AppVersion:   "0.7.11",
			VerifyBundle: func(string) error { return nil },
		})
		if err != nil || seed == nil {
			t.Fatalf("stage full capsule failed: seed=%+v err=%v", seed, err)
		}
		if _, err := os.Stat(filepath.Join(seed.Directory, "otto-plugin-home-ui.tar.gz")); err != nil {
			t.Fatalf("expected home ui archive staged: %v", err)
		}
	})
}

func TestStageDistributionSeedFailsClosedOnTamperAndSealFailure(t *testing.T) {
	t.Run("rejected bundle seal leaves profile untouched", func(t *testing.T) {
		appDir, _, _, _ := buildSeedBundleFixture(t, "basic", []string{"agents", "threads"}, "0.7.11")
		profile := t.TempDir()
		_, err := StageDistributionSeed(StageDistributionSeedOptions{
			AppBundleDir: appDir,
			ProfileDir:   profile,
			AppVersion:   "0.7.11",
			VerifyBundle: func(string) error { return errors.New("invalid code signature") },
		})
		if err == nil {
			t.Fatal("expected failure on rejected bundle seal")
		}
		if _, statErr := os.Stat(filepath.Join(profile, "release-seeds")); !os.IsNotExist(statErr) {
			t.Fatalf("rejected seal must not create release-seeds dir, err=%v", statErr)
		}
	})

	t.Run("corrupt archive fails closed and cleans temporary staging directory", func(t *testing.T) {
		appDir, manifestBody, _, _ := buildSeedBundleFixture(t, "basic", []string{"agents", "threads"}, "0.7.11")
		corruptPath := filepath.Join(appDir, "Contents", "Resources", "first-party-seed", expectedSeedArchive("threads"))
		if err := os.WriteFile(corruptPath, []byte("tampered-bytes!"), 0600); err != nil {
			t.Fatal(err)
		}
		profile := t.TempDir()
		_, err := StageDistributionSeed(StageDistributionSeedOptions{
			AppBundleDir: appDir,
			ProfileDir:   profile,
			AppVersion:   "0.7.11",
			VerifyBundle: func(string) error { return nil },
		})
		if err == nil {
			t.Fatal("expected failure on corrupt archive")
		}
		if _, statErr := os.Stat(filepath.Join(profile, "release-seeds", digest(manifestBody))); !os.IsNotExist(statErr) {
			t.Fatalf("corrupt archive must not publish release-seeds/<sha>, err=%v", statErr)
		}
		entries, _ := os.ReadDir(filepath.Join(profile, "release-seeds"))
		if len(entries) != 0 {
			t.Fatalf("corrupt archive left temp files behind: %v", entries)
		}
	})

	t.Run("symlink archive is rejected", func(t *testing.T) {
		appDir, _, _, _ := buildSeedBundleFixture(t, "basic", []string{"agents", "threads"}, "0.7.11")
		archivePath := filepath.Join(appDir, "Contents", "Resources", "first-party-seed", expectedSeedArchive("agents"))
		target := filepath.Join(t.TempDir(), "real-archive")
		raw, err := os.ReadFile(archivePath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, raw, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(archivePath); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, archivePath); err != nil {
			t.Fatal(err)
		}
		_, err = StageDistributionSeed(StageDistributionSeedOptions{
			AppBundleDir: appDir,
			ProfileDir:   t.TempDir(),
			AppVersion:   "0.7.11",
			VerifyBundle: func(string) error { return nil },
		})
		if err == nil {
			t.Fatal("expected symlink archive to be rejected")
		}
	})
}
