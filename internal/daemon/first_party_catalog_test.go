package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"otto/internal/meta"
	"otto/internal/settings"
	"otto/internal/state"
)

func writeVerifiedWorkerPackage(t *testing.T, root, slug, version string) {
	t.Helper()
	pkgDir := filepath.Join(root, slug, "versions", version)
	if err := os.MkdirAll(filepath.Join(pkgDir, "ui"), 0700); err != nil {
		t.Fatal(err)
	}
	assetName := fmt.Sprintf("otto-plugin-%s-%s-%s", slug, runtime.GOOS, runtime.GOARCH)
	exeBytes := []byte("verified-worker-" + slug + "-" + version)
	if err := os.WriteFile(filepath.Join(pkgDir, assetName), exeBytes, 0755); err != nil {
		t.Fatal(err)
	}
	uiBytes := []byte(`{"schema":1,"plugin":"` + slug + `","routes":{},"embeds":{},"styles":[],"hostModules":[],"assets":{}}`)
	if err := os.WriteFile(filepath.Join(pkgDir, "ui", "manifest.json"), uiBytes, 0644); err != nil {
		t.Fatal(err)
	}
	manifestObj := map[string]any{
		"schema":          1,
		"plugin":          slug,
		"version":         version,
		"os":              runtime.GOOS,
		"arch":            runtime.GOARCH,
		"host_abi":        1,
		"worker_protocol": 1,
		"executable": map[string]any{
			"file":   assetName,
			"sha256": sha256HexBytes(exeBytes),
		},
		"ui": map[string]any{
			"manifest": "ui/manifest.json",
			"sha256":   sha256HexBytes(uiBytes),
		},
		"tools": []string{},
	}
	manifestBytes, err := json.Marshal(manifestObj)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "otto-plugin.json"), manifestBytes, 0644); err != nil {
		t.Fatal(err)
	}
	activeObj := map[string]any{
		"version": version,
		"asset":   assetName,
		"sha256":  sha256HexBytes(exeBytes),
		"package": map[string]any{
			"manifest":       "otto-plugin.json",
			"sha256":         sha256HexBytes(manifestBytes),
			"archive_sha256": sha256HexBytes([]byte("archive-" + slug + "-" + version)),
		},
	}
	activeBytes, err := json.Marshal(activeObj)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, slug, "active.json"), activeBytes, 0644); err != nil {
		t.Fatal(err)
	}
}

func pollCatalogJobState(t *testing.T, handler http.Handler, token, slug string) FirstPartyCatalogRow {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		w := call(t, handler, http.MethodGet, firstPartyCatalogRoute, "", token, func(r *http.Request) {
			r.Header.Set("Origin", "wails://wails")
		})
		status(t, w, http.StatusOK)
		var cat FirstPartyCatalog
		if err := json.Unmarshal(w.Body.Bytes(), &cat); err != nil {
			t.Fatalf("decode catalog: %v", err)
		}
		for i := range cat.Plugins {
			if cat.Plugins[i].Slug == slug {
				if cat.Plugins[i].Job != nil && cat.Plugins[i].Job.State != "installing" {
					return cat.Plugins[i]
				}
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for first-party job for %s", slug)
	return FirstPartyCatalogRow{}
}

func TestFirstPartyCatalogWailsFirstRunBasicSelectionAndGuards(t *testing.T) {
	pluginRoot := t.TempDir()
	writeVerifiedWorkerPackage(t, pluginRoot, "agents", "0.7.11")
	writeVerifiedWorkerPackage(t, pluginRoot, "threads", "0.7.11")

	gateHold := make(chan struct{})
	gateEntered := make(chan struct{}, 1)
	gateClosed := false
	releaseGate := func() {
		if !gateClosed {
			gateClosed = true
			close(gateHold)
		}
	}
	t.Cleanup(releaseGate)

	f := integrated(t, func(store *state.Store, options *BootOptions) {
		options.HostOptions.AllowWailsNativeOrigin = true
		options.Environment = append(append([]string{}, options.Environment...), envDesktopFirstPartyPluginDir+"="+pluginRoot)
		options.FirstPartyInstaller = func(_ context.Context, root, slug, channel string) error {
			switch slug {
			case "git":
				writeVerifiedWorkerPackage(t, root, "git", "0.7.11-rc.1")
				return nil
			case "vault":
				writeVerifiedWorkerPackage(t, root, "vault", "0.7.11")
				return nil
			case "ci":
				return errors.New("synthetic install error")
			case "browser":
				select {
				case gateEntered <- struct{}{}:
				default:
				}
				<-gateHold
				writeVerifiedWorkerPackage(t, root, "browser", "0.7.11")
				return nil
			default:
				return errors.New("unexpected slug")
			}
		}
		// Seed a completed first-run Basic profile in SQLite.
		raw, err := json.Marshal(ProfileDistribution{
			ProfileExisted: false,
			SeedComplete:   true,
			Choices:        basicChoiceMap(),
			DefaultRoute:   "threads",
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := settings.New(store).Put(context.Background(), meta.FirstPartyDistributionKey, json.RawMessage(raw)); err != nil {
			t.Fatal(err)
		}
	})

	_, rootToken := seedAccount(t, f, "owner", true)
	_, memberToken := seedAccount(t, f, "member", false)

	wailsHeader := func(r *http.Request) { r.Header.Set("Origin", "wails://wails") }

	// 1. First-run Basic catalog listing via Wails origin shows 21 plugins with
	//    verified agents + threads active and git unselected/uninstalled.
	w := call(t, f.app.handler, http.MethodGet, firstPartyCatalogRoute, "", rootToken, wailsHeader)
	status(t, w, http.StatusOK)
	var initial FirstPartyCatalog
	if err := json.Unmarshal(w.Body.Bytes(), &initial); err != nil {
		t.Fatalf("decode initial catalog: %v", err)
	}
	if !initial.Available || initial.Reason != nil || len(initial.Plugins) != 21 {
		t.Fatalf("unexpected catalog envelope: available=%v reason=%v count=%d", initial.Available, initial.Reason, len(initial.Plugins))
	}
	bySlug := make(map[string]FirstPartyCatalogRow, len(initial.Plugins))
	for i := range initial.Plugins {
		bySlug[initial.Plugins[i].Slug] = initial.Plugins[i]
	}
	if bySlug["agents"].InstalledVersion == nil || *bySlug["agents"].InstalledVersion != "0.7.11" || *bySlug["agents"].InstalledChannel != "stable" {
		t.Fatalf("expected verified agents stable 0.7.11, got %+v", bySlug["agents"])
	}
	if bySlug["threads"].InstalledVersion == nil || *bySlug["threads"].InstalledVersion != "0.7.11" {
		t.Fatalf("expected verified threads stable 0.7.11, got %+v", bySlug["threads"])
	}
	if bySlug["git"].InstalledVersion != nil {
		t.Fatalf("expected git uninstalled on fresh Basic, got %+v", bySlug["git"])
	}

	// 2. Explicit first-run Basic "Install and enable" sends select=true on RC channel.
	w = call(t, f.app.handler, http.MethodPost, firstPartyCatalogRoute+"/git/install", `{"channel":"rc","select":true}`, rootToken, wailsHeader)
	status(t, w, http.StatusAccepted)
	gitRow := pollCatalogJobState(t, f.app.handler, rootToken, "git")
	if gitRow.Job == nil || gitRow.Job.State != "installed" || !gitRow.Job.Selected || gitRow.Job.Channel != "rc" {
		t.Fatalf("expected git installed+selected rc job, got %+v", gitRow.Job)
	}
	if gitRow.InstalledVersion == nil || *gitRow.InstalledVersion != "0.7.11-rc.1" || *gitRow.InstalledChannel != "rc" {
		t.Fatalf("expected verified git rc active version, got %+v", gitRow)
	}

	// Verify /api/v1/meta reflects git=true while vault remains false and desktop_default_route stays threads.
	w = call(t, f.app.handler, http.MethodGet, "/api/v1/meta", "", rootToken, wailsHeader)
	status(t, w, http.StatusOK)
	var metaResp meta.Response
	if err := json.Unmarshal(w.Body.Bytes(), &metaResp); err != nil {
		t.Fatalf("decode meta: %v", err)
	}
	if metaResp.FirstPartyProfile == nil || !metaResp.FirstPartyProfile.Choices["git"] || metaResp.FirstPartyProfile.Choices["vault"] {
		t.Fatalf("meta choices did not reflect git=true vault=false: %+v", metaResp.FirstPartyProfile)
	}
	if metaResp.DesktopDefaultRoute == nil || *metaResp.DesktopDefaultRoute != "threads" {
		t.Fatalf("desktop_default_route drifted: %v", metaResp.DesktopDefaultRoute)
	}

	// 3. Channel-only install (select omitted) must NOT enable vault in first_party_distribution_v1.
	w = call(t, f.app.handler, http.MethodPost, firstPartyCatalogRoute+"/vault/install", `{"channel":"stable"}`, rootToken, wailsHeader)
	status(t, w, http.StatusAccepted)
	vaultRow := pollCatalogJobState(t, f.app.handler, rootToken, "vault")
	if vaultRow.Job == nil || vaultRow.Job.State != "installed" || vaultRow.Job.Selected {
		t.Fatalf("channel-only install must keep selected=false, got %+v", vaultRow.Job)
	}
	w = call(t, f.app.handler, http.MethodGet, "/api/v1/meta", "", rootToken, wailsHeader)
	status(t, w, http.StatusOK)
	if err := json.Unmarshal(w.Body.Bytes(), &metaResp); err != nil {
		t.Fatal(err)
	}
	if metaResp.FirstPartyProfile.Choices["vault"] {
		t.Fatal("channel-only install must not mark vault selected")
	}

	// 4. Failed install with select=true must NOT mark ci enabled.
	w = call(t, f.app.handler, http.MethodPost, firstPartyCatalogRoute+"/ci/install", `{"channel":"stable","select":true}`, rootToken, wailsHeader)
	status(t, w, http.StatusAccepted)
	ciRow := pollCatalogJobState(t, f.app.handler, rootToken, "ci")
	if ciRow.Job == nil || ciRow.Job.State != "failed" || ciRow.Job.Selected || ciRow.Job.Message == nil {
		t.Fatalf("expected failed ci job without selection, got %+v", ciRow.Job)
	}
	w = call(t, f.app.handler, http.MethodGet, "/api/v1/meta", "", rootToken, wailsHeader)
	status(t, w, http.StatusOK)
	if err := json.Unmarshal(w.Body.Bytes(), &metaResp); err != nil {
		t.Fatal(err)
	}
	if metaResp.FirstPartyProfile.Choices["ci"] {
		t.Fatal("failed install must not mark ci selected")
	}

	// 5. Single-flight 409 Conflict while an install is active.
	w = call(t, f.app.handler, http.MethodPost, firstPartyCatalogRoute+"/browser/install", `{"channel":"stable","select":true}`, rootToken, wailsHeader)
	status(t, w, http.StatusAccepted)
	<-gateEntered
	w = call(t, f.app.handler, http.MethodPost, firstPartyCatalogRoute+"/git/install", `{"channel":"stable"}`, rootToken, wailsHeader)
	status(t, w, http.StatusConflict)
	releaseGate()
	_ = pollCatalogJobState(t, f.app.handler, rootToken, "browser")

	// 6. Strict desktop authorization, forwarded headers, non-root, and input validation.
	w = call(t, f.app.handler, http.MethodGet, firstPartyCatalogRoute, "", "", wailsHeader)
	status(t, w, http.StatusUnauthorized)

	w = call(t, f.app.handler, http.MethodGet, firstPartyCatalogRoute, "", memberToken, wailsHeader)
	status(t, w, http.StatusForbidden)

	w = call(t, f.app.handler, http.MethodGet, firstPartyCatalogRoute, "", rootToken, func(r *http.Request) {
		r.Header.Set("Origin", "http://127.0.0.1:17700")
	})
	status(t, w, http.StatusForbidden)

	w = call(t, f.app.handler, http.MethodGet, firstPartyCatalogRoute, "", rootToken, func(r *http.Request) {
		r.Header.Set("Origin", "wails://wails")
		r.Header.Set("X-Forwarded-For", "127.0.0.1")
	})
	status(t, w, http.StatusForbidden)

	w = call(t, f.app.handler, http.MethodPost, firstPartyCatalogRoute+"/unknown/install", `{"channel":"stable"}`, rootToken, wailsHeader)
	status(t, w, http.StatusBadRequest)

	w = call(t, f.app.handler, http.MethodPost, firstPartyCatalogRoute+"/git/install", `{"channel":"nightly"}`, rootToken, wailsHeader)
	status(t, w, http.StatusBadRequest)
}

func TestVerifiedActiveFirstPartyVersionAcceptsVPrefixedWorkerAndSchema2UIOnly(t *testing.T) {
	root := t.TempDir()
	writeVerifiedWorkerPackage(t, root, "agents", "v0.9.6-rc.1")
	ver, ok := verifiedActiveFirstPartyVersion(root, "agents")
	if !ok || ver != "v0.9.6-rc.1" || firstPartyChannelOfVersion(ver) != "rc" {
		t.Fatalf("expected verified v-prefixed worker version, got %q ok=%v", ver, ok)
	}

	homeVer := "v0.9.5-rc.19+source.d744fbacf444"
	homePkgDir := filepath.Join(root, "home", "versions", homeVer)
	if err := os.MkdirAll(filepath.Join(homePkgDir, "ui"), 0755); err != nil {
		t.Fatal(err)
	}
	uiBytes := []byte(`{"schema":1,"plugin":"home","routes":{},"embeds":{},"styles":[],"hostModules":[],"assets":{}}`)
	if err := os.WriteFile(filepath.Join(homePkgDir, "ui", "manifest.json"), uiBytes, 0644); err != nil {
		t.Fatal(err)
	}
	manifestBytes, err := json.Marshal(map[string]any{
		"schema":   2,
		"kind":     "ui_only",
		"plugin":   "home",
		"version":  homeVer,
		"host_abi": 1,
		"ui":       map[string]any{"manifest": "ui/manifest.json", "sha256": sha256HexBytes(uiBytes)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(homePkgDir, "otto-plugin.json"), manifestBytes, 0644); err != nil {
		t.Fatal(err)
	}
	archiveSHA := sha256HexBytes([]byte("home-ui-archive"))
	activeBytes, err := json.Marshal(map[string]any{
		"kind":    "ui_only",
		"version": homeVer,
		"package": map[string]any{
			"manifest":       "otto-plugin.json",
			"sha256":         sha256HexBytes(manifestBytes),
			"archive_sha256": archiveSHA,
		},
		"source": map[string]any{
			"tag":               "v0.9.5-rc.19",
			"commit":            strings.Repeat("d", 40),
			"ui_archive_sha256": archiveSHA,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "home", "active.json"), activeBytes, 0644); err != nil {
		t.Fatal(err)
	}
	ver, ok = verifiedActiveFirstPartyVersion(root, "home")
	if !ok || ver != homeVer || firstPartyChannelOfVersion(ver) != "rc" {
		t.Fatalf("expected verified schema-2 ui_only home version, got %q ok=%v", ver, ok)
	}
}

func TestFirstPartyCatalogFallsBackToProfileDataDirPlugins(t *testing.T) {
	f := integrated(t, func(store *state.Store, options *BootOptions) {
		options.HostOptions.AllowWailsNativeOrigin = true
		dataDir, err := ownedStateDirectory(context.Background(), store)
		if err != nil {
			t.Fatal(err)
		}
		writeVerifiedWorkerPackage(t, filepath.Join(dataDir, "first-party-plugins"), "agents", "v0.9.6-rc.1")
	})
	_, rootToken := seedAccount(t, f, "owner", true)
	wailsHeader := func(r *http.Request) { r.Header.Set("Origin", "wails://wails") }

	w := call(t, f.app.handler, http.MethodGet, firstPartyCatalogRoute, "", rootToken, wailsHeader)
	status(t, w, http.StatusOK)
	var cat FirstPartyCatalog
	if err := json.Unmarshal(w.Body.Bytes(), &cat); err != nil {
		t.Fatalf("decode catalog: %v", err)
	}
	if cat.Available || cat.Reason == nil || !strings.Contains(*cat.Reason, envFirstPartyCatalogBin) {
		t.Fatalf("expected missing-binary reason with resolved DataDir root, got available=%v reason=%v", cat.Available, cat.Reason)
	}
	var agentsRow, gitRow FirstPartyCatalogRow
	for i := range cat.Plugins {
		switch cat.Plugins[i].Slug {
		case "agents":
			agentsRow = cat.Plugins[i]
		case "git":
			gitRow = cat.Plugins[i]
		}
	}
	if agentsRow.InstalledVersion == nil || *agentsRow.InstalledVersion != "v0.9.6-rc.1" || agentsRow.InstalledChannel == nil || *agentsRow.InstalledChannel != "rc" {
		t.Fatalf("expected verified DataDir fallback agents version, got %+v", agentsRow)
	}
	if gitRow.InstalledVersion != nil {
		t.Fatalf("expected uninstalled git row, got %+v", gitRow)
	}

	// An explicit relative OTTO_FIRST_PARTY_PLUGIN_DIR must not silently fall back to DataDir.
	fInvalid := integrated(t, func(store *state.Store, options *BootOptions) {
		options.HostOptions.AllowWailsNativeOrigin = true
		options.Environment = append(append([]string{}, options.Environment...), envFirstPartyPluginDir+"=relative/plugins")
		dataDir, err := ownedStateDirectory(context.Background(), store)
		if err != nil {
			t.Fatal(err)
		}
		writeVerifiedWorkerPackage(t, filepath.Join(dataDir, "first-party-plugins"), "agents", "v0.9.6-rc.1")
	})
	_, invalidRootToken := seedAccount(t, fInvalid, "owner", true)
	w = call(t, fInvalid.app.handler, http.MethodGet, firstPartyCatalogRoute, "", invalidRootToken, wailsHeader)
	status(t, w, http.StatusOK)
	var invalidCat FirstPartyCatalog
	if err := json.Unmarshal(w.Body.Bytes(), &invalidCat); err != nil {
		t.Fatalf("decode invalid catalog: %v", err)
	}
	if invalidCat.Available || invalidCat.Reason == nil || !strings.Contains(*invalidCat.Reason, envFirstPartyPluginDir) {
		t.Fatalf("expected explicit relative env rejection, got available=%v reason=%v", invalidCat.Available, invalidCat.Reason)
	}
	for i := range invalidCat.Plugins {
		if invalidCat.Plugins[i].Slug == "agents" && invalidCat.Plugins[i].InstalledVersion != nil {
			t.Fatalf("explicit relative env must not fall back to DataDir, got %+v", invalidCat.Plugins[i])
		}
	}
}

func TestFirstPartyCatalogAdoptedProfileExistedFallbackEnvUnset(t *testing.T) {
	f := integrated(t, func(store *state.Store, options *BootOptions) {
		options.HostOptions.AllowWailsNativeOrigin = true
		filtered := make([]string, 0, len(options.Environment))
		for _, entry := range options.Environment {
			if !strings.HasPrefix(entry, envFirstPartyPluginDir+"=") {
				filtered = append(filtered, entry)
			}
		}
		options.Environment = filtered
		dataDir, err := ownedStateDirectory(context.Background(), store)
		if err != nil {
			t.Fatal(err)
		}
		writeVerifiedWorkerPackage(t, filepath.Join(dataDir, "first-party-plugins"), "personal-agents", "v0.9.6-rc.5")
		writeVerifiedWorkerPackage(t, filepath.Join(dataDir, "first-party-plugins"), "git", "v0.9.6-rc.5")
		raw, err := json.Marshal(ProfileDistribution{
			ProfileExisted: true,
			SeedComplete:   true,
			Choices:        basicChoiceMap(),
			DefaultRoute:   "threads",
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := settings.New(store).Put(context.Background(), meta.FirstPartyDistributionKey, json.RawMessage(raw)); err != nil {
			t.Fatal(err)
		}
	})
	_, rootToken := seedAccount(t, f, "owner", true)
	wailsHeader := func(r *http.Request) { r.Header.Set("Origin", "wails://wails") }

	w := call(t, f.app.handler, http.MethodGet, firstPartyCatalogRoute, "", rootToken, wailsHeader)
	status(t, w, http.StatusOK)
	var cat FirstPartyCatalog
	if err := json.Unmarshal(w.Body.Bytes(), &cat); err != nil {
		t.Fatalf("decode catalog: %v", err)
	}
	found := map[string]string{}
	for i := range cat.Plugins {
		if cat.Plugins[i].InstalledVersion != nil {
			found[cat.Plugins[i].Slug] = *cat.Plugins[i].InstalledVersion
		}
	}
	if found["personal-agents"] != "v0.9.6-rc.5" || found["git"] != "v0.9.6-rc.5" {
		t.Fatalf("expected adopted ProfileExisted=true DataDir fallback versions, got %+v", found)
	}
}
