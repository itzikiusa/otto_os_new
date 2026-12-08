//go:build !connectors_redis_only

package daemon

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"otto/internal/core"
	"otto/internal/dbdrivers/model"
	"otto/internal/dbdrivers/mongoworker"
	"otto/internal/spa"
)

const envConnectorsMongoReadRuntime = "OTTO_CONNECTORS_MONGODB_READ_RUNTIME"

// resolveInstalledConnectorsMongoWorker resolves the attested installed
// first-party "connectors" worker binary via verifiedActiveFirstPartyVersion
// (active.json + otto-plugin.json + ui/manifest.json + O_NOFOLLOW + SHA-256).
// Rejects ui_only packages, tampered/missing binaries, and non-canonical roots.
func resolveInstalledConnectorsMongoWorker(pluginRoot string) (executablePath, attestedSHA256 string, ok bool) {
	version, verified := verifiedActiveFirstPartyVersion(pluginRoot, "connectors")
	if !verified {
		return "", "", false
	}
	canonicalRoot, err := filepath.EvalSymlinks(pluginRoot)
	if err != nil {
		return "", "", false
	}
	activeRaw, err := readCanonicalBoundedRegular(filepath.Join(canonicalRoot, "connectors", "active.json"), firstPartyMaxActivationBytes)
	if err != nil {
		return "", "", false
	}
	var selection struct {
		Kind    string `json:"kind"`
		Version string `json:"version"`
		Asset   string `json:"asset"`
		SHA256  string `json:"sha256"`
	}
	if err := json.Unmarshal(activeRaw, &selection); err != nil {
		return "", "", false
	}
	expectedAsset := fmt.Sprintf("otto-plugin-connectors-%s-%s", runtime.GOOS, runtime.GOARCH)
	if selection.Kind != "" ||
		selection.Version != version ||
		selection.Asset != expectedAsset ||
		!validLowerHexSHA256(selection.SHA256) {
		return "", "", false
	}
	return filepath.Join(canonicalRoot, "connectors", "versions", version, selection.Asset), selection.SHA256, true
}

// wrapMongoReadWorker wraps the host MongoDB driver with the attested installed
// --mongo-driver saved-read worker when opted in via
// OTTO_CONNECTORS_MONGODB_READ_RUNTIME=1 (or narrow fake-worker test seam
// BootOptions.mongoWorkerStart). Credential lookup, role/scope/write policy,
// and remembered SQLite profiles remain host-owned.
func wrapMongoReadWorker(dataDir string, base model.Driver, options BootOptions) (model.Driver, func() error, error) {
	if options.mongoWorkerStart != nil {
		drv, err := mongoworker.New(base, mongoworker.Options{
			Executable: "/test/attested/otto-plugin-connectors",
			Start:      options.mongoWorkerStart,
		})
		if err != nil {
			return nil, nil, err
		}
		return drv, drv.Shutdown, nil
	}

	lookup := lookupEnvFrom(options.Environment)
	if raw, ok := lookup(envConnectorsMongoReadRuntime); ok && strings.TrimSpace(raw) == "1" {
		pluginRoot := spa.ResolveFirstPartyPluginDir(lookup, dataDir)
		execPath, attestedSHA, ok := resolveInstalledConnectorsMongoWorker(pluginRoot)
		if !ok {
			return nil, nil, core.Error{
				Kind:   core.Invalid,
				Detail: "OTTO_CONNECTORS_MONGODB_READ_RUNTIME=1 requires a verified active first-party connectors worker package",
			}
		}
		drv, err := mongoworker.New(base, mongoworker.Options{
			Executable:     execPath,
			ExpectedSHA256: attestedSHA,
		})
		if err != nil {
			return nil, nil, err
		}
		return drv, drv.Shutdown, nil
	}

	return base, nil, nil
}
