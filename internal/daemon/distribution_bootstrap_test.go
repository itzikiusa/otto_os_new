package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"otto/internal/meta"
	"otto/internal/settings"
	"otto/internal/state"
)

func openDistributionTestSettings(t *testing.T) (*settings.SettingsRepo, *state.Store) {
	t.Helper()
	store, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "otto.db"))
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return settings.New(store), store
}

func basicChoiceMap() map[string]bool {
	slugs := meta.CanonicalFirstPartySlugs()
	choices := make(map[string]bool, len(slugs))
	for i := range slugs {
		choices[slugs[i]] = slugs[i] == "agents" || slugs[i] == "threads"
	}
	return choices
}

func fullChoiceMap() map[string]bool {
	slugs := meta.CanonicalFirstPartySlugs()
	choices := make(map[string]bool, len(slugs))
	for i := range slugs {
		choices[slugs[i]] = true
	}
	return choices
}

func testDistributionReceipt(t *testing.T, abi []byte, manifestTag string) DistributionReceipt {
	t.Helper()
	return DistributionReceipt{
		Directory:       filepath.Join(t.TempDir(), "release-seeds", manifestTag),
		ManifestSHA256:  sha256HexBytes([]byte("manifest-" + manifestTag)),
		BuildSHA256:     sha256HexBytes([]byte("build-" + manifestTag)),
		HostUIAbiSHA256: sha256HexBytes(abi),
	}
}

func readStoredDistribution(t *testing.T, repo *settings.SettingsRepo) ProfileDistribution {
	t.Helper()
	raw, err := repo.Get(context.Background(), meta.FirstPartyDistributionKey)
	if err != nil {
		t.Fatalf("read distribution setting: %v", err)
	}
	if raw == nil {
		t.Fatal("expected stored first_party_distribution_v1 row")
	}
	var out ProfileDistribution
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal distribution state: %v", err)
	}
	return out
}

func readStoredDistributionAny(t *testing.T, repo *settings.SettingsRepo) any {
	t.Helper()
	raw, err := repo.Get(context.Background(), meta.FirstPartyDistributionKey)
	if err != nil || raw == nil {
		t.Fatalf("read raw distribution setting: raw=%v err=%v", raw, err)
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode raw distribution setting: %v", err)
	}
	return out
}

func TestManagedDistributionReceiptRespectsAdminOverrides(t *testing.T) {
	abi := []byte(`{"schema":1}`)
	receipt := testDistributionReceipt(t, abi, "basic")
	baseEnv := []string{
		envDesktopFirstPartySeedDir + "=" + receipt.Directory,
		envDesktopFirstPartySeedManifestSHA + "=" + receipt.ManifestSHA256,
		envDesktopFirstPartySeedBuildSHA + "=" + receipt.BuildSHA256,
		envDesktopFirstPartySeedUIABISHA + "=" + receipt.HostUIAbiSHA256,
	}

	got := ManagedDistributionReceipt(lookupEnvFrom(baseEnv))
	if got == nil || *got != receipt {
		t.Fatalf("expected managed receipt %+v, got %+v", receipt, got)
	}

	for _, override := range []string{
		envFirstPartyPluginDir + "=/tmp/admin-plugins",
		envFirstPartyCatalogBin + "=/tmp/admin-catalog",
	} {
		overridden := append(append([]string{}, baseEnv...), override)
		if rec := ManagedDistributionReceipt(lookupEnvFrom(overridden)); rec != nil {
			t.Fatalf("override %q must bypass release seed receipt, got %+v", override, rec)
		}
	}
}

func TestAdoptDistributionOnceFreshBasicAndFull(t *testing.T) {
	ctx := context.Background()
	abi := []byte(`{"schema":1,"host":"wails"}`)

	t.Run("fresh basic sets choices default route and meta projection", func(t *testing.T) {
		repo, _ := openDistributionTestSettings(t)
		receipt := testDistributionReceipt(t, abi, "basic-1")
		calls := 0
		var captured DistributionChoices

		opts := distributionAdoptOptions{
			Version:   "0.7.11",
			LookupEnv: lookupEnvFrom([]string{}),
			LoadHostUI: func() ([]byte, bool, error) {
				return abi, true, nil
			},
			RunCatalog: func(_ context.Context, rec DistributionReceipt, version string, hostABI []byte, profile DistributionChoices) (DistributionResult, error) {
				calls++
				captured = profile
				if rec != receipt || version != "0.7.11" || string(hostABI) != string(abi) {
					t.Fatalf("unexpected catalog inputs: rec=%+v version=%q", rec, version)
				}
				return DistributionResult{
					Choices:        basicChoiceMap(),
					DefaultRoute:   "threads",
					Blocked:        map[string]string{},
					Pending:        map[string]string{},
					SeededVersions: map[string]string{"agents": "v1.0.0", "threads": "v1.0.0"},
				}, nil
			},
		}

		if err := AdoptDistributionOnce(ctx, repo, receipt, false, opts); err != nil {
			t.Fatalf("fresh basic adoption failed: %v", err)
		}
		if calls != 1 {
			t.Fatalf("expected 1 catalog call, got %d", calls)
		}
		if captured.Exists || captured.SeedComplete || len(captured.Legacy) != 0 || captured.Choices != nil {
			t.Fatalf("unexpected fresh profile payload sent to catalog: %+v", captured)
		}

		stored := readStoredDistribution(t, repo)
		if stored.ProfileExisted || !stored.SeedComplete || stored.DefaultRoute != "threads" || stored.FailedManifest != nil {
			t.Fatalf("unexpected stored basic distribution: %+v", stored)
		}
		if !stored.Choices["agents"] || !stored.Choices["threads"] || stored.Choices["git"] {
			t.Fatalf("unexpected stored basic choices: %+v", stored.Choices)
		}

		// Verify exact compatibility with /api/v1/meta projection helpers.
		rawAny := readStoredDistributionAny(t, repo)
		if !meta.RequestsBasicDefault(rawAny) {
			t.Fatal("fresh basic profile should request desktop_default_route=threads")
		}
		proj := meta.ProjectFirstPartyChoices(rawAny, false)
		if proj == nil || !proj.CompatibilityFallback || !proj.Choices["threads"] || proj.Choices["git"] {
			t.Fatalf("unexpected meta projection: %+v", proj)
		}

		// Steady-state second boot must skip catalog invocation in 1 SQL read.
		if err := AdoptDistributionOnce(ctx, repo, receipt, true, opts); err != nil {
			t.Fatalf("second boot failed: %v", err)
		}
		if calls != 1 {
			t.Fatalf("steady-state boot must not re-run catalog, got %d calls", calls)
		}
	})

	t.Run("fresh full enables all 21 plugins with no default route override", func(t *testing.T) {
		repo, _ := openDistributionTestSettings(t)
		receipt := testDistributionReceipt(t, abi, "full-1")
		opts := distributionAdoptOptions{
			Version:   "0.7.11",
			LookupEnv: lookupEnvFrom([]string{}),
			LoadHostUI: func() ([]byte, bool, error) {
				return abi, true, nil
			},
			RunCatalog: func(_ context.Context, _ DistributionReceipt, _ string, _ []byte, _ DistributionChoices) (DistributionResult, error) {
				return DistributionResult{
					Choices:        fullChoiceMap(),
					DefaultRoute:   "",
					Blocked:        map[string]string{},
					Pending:        map[string]string{},
					SeededVersions: map[string]string{"agents": "v1.0.0"},
				}, nil
			},
		}

		if err := AdoptDistributionOnce(ctx, repo, receipt, false, opts); err != nil {
			t.Fatalf("fresh full adoption failed: %v", err)
		}
		stored := readStoredDistribution(t, repo)
		if stored.ProfileExisted || !stored.SeedComplete || stored.DefaultRoute != "" || len(stored.Choices) != 21 {
			t.Fatalf("unexpected stored full distribution: %+v", stored)
		}
		rawAny := readStoredDistributionAny(t, repo)
		if meta.RequestsBasicDefault(rawAny) {
			t.Fatal("fresh full profile must not request desktop_default_route=threads")
		}
	})
}

func TestAdoptDistributionOnceUpgradePreservesLegacyAndChoices(t *testing.T) {
	ctx := context.Background()
	abi := []byte(`{"schema":1,"host":"wails"}`)
	repo, _ := openDistributionTestSettings(t)
	receipt := testDistributionReceipt(t, abi, "upgrade-basic")

	var captured DistributionChoices
	opts := distributionAdoptOptions{
		Version:   "0.7.11",
		LookupEnv: lookupEnvFrom([]string{}),
		LoadHostUI: func() ([]byte, bool, error) {
			return abi, true, nil
		},
		RunCatalog: func(_ context.Context, _ DistributionReceipt, _ string, _ []byte, profile DistributionChoices) (DistributionResult, error) {
			captured = profile
			// Existing profile preserves prior availability even when Basic DMG is installed.
			preserved := make(map[string]bool, len(profile.Legacy))
			for slug, enabled := range profile.Legacy {
				preserved[slug] = enabled
			}
			return DistributionResult{
				Choices:        preserved,
				DefaultRoute:   "",
				Blocked:        map[string]string{},
				Pending:        map[string]string{},
				SeededVersions: map[string]string{"agents": "v1.0.0", "threads": "v1.0.0"},
			}, nil
		},
	}

	if err := AdoptDistributionOnce(ctx, repo, receipt, true, opts); err != nil {
		t.Fatalf("upgrade adoption failed: %v", err)
	}
	if !captured.Exists || len(captured.Legacy) != 21 || !captured.Legacy["git"] {
		t.Fatalf("upgrade must supply all 21 legacy slugs as true, got %+v", captured)
	}
	stored := readStoredDistribution(t, repo)
	if !stored.ProfileExisted || !stored.SeedComplete || !stored.Choices["git"] || stored.DefaultRoute != "" {
		t.Fatalf("upgrade must preserve choices without default route override: %+v", stored)
	}
	rawAny := readStoredDistributionAny(t, repo)
	if meta.RequestsBasicDefault(rawAny) {
		t.Fatal("upgraded profile must never request desktop_default_route=threads")
	}
}

func TestAdoptDistributionOnceInterruptedRetryFailedSuppressionAndABIMismatch(t *testing.T) {
	ctx := context.Background()
	abi := []byte(`{"schema":1,"host":"wails"}`)
	repo, _ := openDistributionTestSettings(t)

	receipt1 := testDistributionReceipt(t, abi, "bad-manifest")
	calls := 0
	failOpts := distributionAdoptOptions{
		Version:   "0.7.11",
		LookupEnv: lookupEnvFrom([]string{}),
		LoadHostUI: func() ([]byte, bool, error) {
			return abi, true, nil
		},
		RunCatalog: func(_ context.Context, _ DistributionReceipt, _ string, _ []byte, profile DistributionChoices) (DistributionResult, error) {
			calls++
			if profile.Exists {
				t.Fatal("interrupted fresh install must remain profile_existed=false")
			}
			return DistributionResult{}, errors.New("corrupt archive")
		},
	}

	// First boot fails: records profile_existed=false + failed_manifest=receipt1.ManifestSHA256.
	if err := AdoptDistributionOnce(ctx, repo, receipt1, false, failOpts); err == nil {
		t.Fatal("expected failure on bad manifest")
	}
	stored := readStoredDistribution(t, repo)
	if stored.ProfileExisted || stored.SeedComplete || stored.FailedManifest == nil || *stored.FailedManifest != receipt1.ManifestSHA256 {
		t.Fatalf("unexpected state after failed adoption: %+v", stored)
	}

	// Second boot with SAME failed manifest is suppressed (0 additional catalog calls).
	if err := AdoptDistributionOnce(ctx, repo, receipt1, true, failOpts); err != nil {
		t.Fatalf("failed manifest suppression should return nil, got %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected failed manifest to be suppressed, got %d calls", calls)
	}

	// Third boot with DIFFERENT valid manifest retries and preserves profile_existed=false!
	receipt2 := testDistributionReceipt(t, abi, "good-manifest")
	var retryProfile DistributionChoices
	goodOpts := distributionAdoptOptions{
		Version:   "0.7.11",
		LookupEnv: lookupEnvFrom([]string{}),
		LoadHostUI: func() ([]byte, bool, error) {
			return abi, true, nil
		},
		RunCatalog: func(_ context.Context, _ DistributionReceipt, _ string, _ []byte, profile DistributionChoices) (DistributionResult, error) {
			retryProfile = profile
			return DistributionResult{
				Choices:        basicChoiceMap(),
				DefaultRoute:   "threads",
				Blocked:        map[string]string{},
				Pending:        map[string]string{},
				SeededVersions: map[string]string{"agents": "v1.0.0", "threads": "v1.0.0"},
			}, nil
		},
	}
	// Notice profileExisted=true on disk now because SQLite DB already exists from boot #1,
	// yet persisted ProfileDistribution keeps profile_existed=false!
	if err := AdoptDistributionOnce(ctx, repo, receipt2, true, goodOpts); err != nil {
		t.Fatalf("retry with new valid manifest failed: %v", err)
	}
	if retryProfile.Exists {
		t.Fatal("retry of interrupted fresh install must keep exists=false")
	}
	stored = readStoredDistribution(t, repo)
	if stored.ProfileExisted || !stored.SeedComplete || stored.FailedManifest != nil || stored.DefaultRoute != "threads" {
		t.Fatalf("unexpected state after recovery: %+v", stored)
	}

	// ABI mismatch must fail before invoking catalog runner.
	repo2, _ := openDistributionTestSettings(t)
	badABIReceipt := testDistributionReceipt(t, []byte(`{"schema":1,"host":"other"}`), "abi-mismatch")
	ranCatalog := false
	mismatchOpts := distributionAdoptOptions{
		Version:   "0.7.11",
		LookupEnv: lookupEnvFrom([]string{}),
		LoadHostUI: func() ([]byte, bool, error) {
			return abi, true, nil
		},
		RunCatalog: func(_ context.Context, _ DistributionReceipt, _ string, _ []byte, _ DistributionChoices) (DistributionResult, error) {
			ranCatalog = true
			return DistributionResult{}, nil
		},
	}
	if err := AdoptDistributionOnce(ctx, repo2, badABIReceipt, false, mismatchOpts); err == nil {
		t.Fatal("expected ABI mismatch error")
	}
	if ranCatalog {
		t.Fatal("catalog must not be invoked when host UI ABI digest mismatches")
	}
}

func TestDistributionProfileExistedAt(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "otto.db")
	if distributionProfileExistedAt(missing) {
		t.Fatal("missing DB path should report profileExisted=false")
	}
	if err := os.WriteFile(missing, []byte("sqlite"), 0600); err != nil {
		t.Fatal(err)
	}
	if !distributionProfileExistedAt(missing) {
		t.Fatal("existing DB path should report profileExisted=true")
	}
}
