package daemon

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"otto/internal/apiclient"
	"otto/internal/apiclienthttp"
	"otto/internal/spa"
)

const envAPIOpenAPIWorker = "OTTO_API_OPENAPI_WORKER"

// resolveInstalledAPIOpenAPIExporter negotiates an optional stateless OpenAPI
// exporter backed by the verified active first-party "api" package worker.
// It is strictly opt-in via OTTO_API_OPENAPI_WORKER=1 and uses the host's
// canonical active.json + otto-plugin.json + SHA-256 verification. Returning
// nil keeps native apiclient.CollectionToOpenAPI active and leaves per-user
// HTTP/gRPC executor transports, cookie jars, and timeout policies untouched.
func resolveInstalledAPIOpenAPIExporter(
	pluginRoot string,
	lookup func(string) (string, bool),
	timeout time.Duration,
) func(context.Context, apiclient.Collection, []apiclient.Request) (map[string]any, error) {
	if pluginRoot == "" || lookup == nil {
		return nil
	}
	raw, ok := lookup(envAPIOpenAPIWorker)
	if !ok || strings.TrimSpace(raw) != "1" {
		return nil
	}
	version, ok := verifiedActiveFirstPartyVersion(pluginRoot, "api")
	if !ok {
		return nil
	}
	versionDir := filepath.Join(pluginRoot, "api", "versions", version)
	return apiclienthttp.NewToggledOpenAPIExporter(true, versionDir, timeout)
}

const envAPIAutomationStepWorker = "OTTO_API_AUTOMATION_STEP_WORKER"

// resolveInstalledAPIAutomationStepEvaluator negotiates the stateless saved
// automation-step evaluator backed by the verified active first-party "api"
// package worker (op="automation-step"). Strictly opt-in via
// OTTO_API_AUTOMATION_STEP_WORKER=1; returning nil keeps native host assertion
// and extraction evaluation active. HTTP execution, auth/credentials, history,
// cookies, tunnels, and scripts remain strictly daemon-owned.
func resolveInstalledAPIAutomationStepEvaluator(
	pluginRoot string,
	lookup func(string) (string, bool),
	timeout time.Duration,
) apiclient.StepEvaluator {
	if pluginRoot == "" || lookup == nil {
		return nil
	}
	raw, ok := lookup(envAPIAutomationStepWorker)
	if !ok || strings.TrimSpace(raw) != "1" {
		return nil
	}
	version, ok := verifiedActiveFirstPartyVersion(pluginRoot, "api")
	if !ok {
		return nil
	}
	versionDir := filepath.Join(pluginRoot, "api", "versions", version)
	return apiclienthttp.NewToggledAutomationStepEvaluator(true, versionDir, timeout)
}

const envAPICurlImportWorker = "OTTO_API_CURL_IMPORT_WORKER"

// resolveInstalledAPICurlImporter negotiates the stateless cURL import parser
// backed by the verified active first-party "api" package worker
// (op="curl-import"). Strictly opt-in via OTTO_API_CURL_IMPORT_WORKER=1;
// returning nil keeps native host apiclient.ParseCurl active. Credential-bearing
// commands, stored secrets, auth/grant policy, and network isolation remain
// strictly daemon-owned.
func resolveInstalledAPICurlImporter(
	pluginRoot string,
	lookup func(string) (string, bool),
	timeout time.Duration,
) func(context.Context, string) (apiclient.ParsedCurl, error) {
	if pluginRoot == "" || lookup == nil {
		return nil
	}
	raw, ok := lookup(envAPICurlImportWorker)
	if !ok || strings.TrimSpace(raw) != "1" {
		return nil
	}
	version, ok := verifiedActiveFirstPartyVersion(pluginRoot, "api")
	if !ok {
		return nil
	}
	versionDir := filepath.Join(pluginRoot, "api", "versions", version)
	return apiclienthttp.NewToggledCurlImporter(true, versionDir, timeout)
}

const envAPIWorkerPersistent = "OTTO_API_WORKER_PERSISTENT"

type resolvedAPIWorkers struct {
	openAPIExporter func(context.Context, apiclient.Collection, []apiclient.Request) (map[string]any, error)
	stepEvaluator   apiclient.StepEvaluator
	curlImporter    func(context.Context, string) (apiclient.ParsedCurl, error)
	persistent      *apiclienthttp.PersistentPackageWorkerSession
}

func envFlagEnabled(lookup func(string) (string, bool), key string) bool {
	if lookup == nil {
		return false
	}
	raw, ok := lookup(key)
	return ok && strings.TrimSpace(raw) == "1"
}

func newAttestedAPIPersistentSession(
	packages *spa.FirstPartyPluginUI,
	lookup func(string) (string, bool),
	timeout time.Duration,
	idleTTL time.Duration,
) *apiclienthttp.PersistentPackageWorkerSession {
	if packages == nil {
		return nil
	}
	gate := apiclienthttp.PersistentWorkerSessionGate{
		EditionEnabled: func() bool {
			return resolveAPIClientEditionWithEnv(nil, lookup).Enabled
		},
		VerifyFresh: func() (apiclienthttp.PersistentWorkerAttestation, bool) {
			att, ok := packages.VerifyAPIWorkerFresh()
			if !ok {
				return apiclienthttp.PersistentWorkerAttestation{}, false
			}
			return apiclienthttp.PersistentWorkerAttestation{
				VersionDir: att.VersionDir(),
				Executable: att.Executable(),
				Recheck:    att.RecheckCurrent,
			}, true
		},
	}
	return apiclienthttp.NewAttestedPersistentPackageWorkerSession(gate, timeout, idleTTL)
}

// resolveInstalledAPIWorkers wires the optional first-party "api" package
// workers into daemon composition. By default (OTTO_API_WORKER_PERSISTENT
// unset or != "1") it preserves exact existing one-shot and native fallbacks.
// When OTTO_API_WORKER_PERSISTENT=1 AND at least one op switch is separately
// enabled, it shares ONE bounded, idle-reaped persistent worker session across
// only the enabled ops, reusing the existing FirstPartyPluginUI verifier so
// warm calls avoid repeating multi-megabyte binary hashes while canonical path,
// active.json, otto-plugin.json, ui/manifest.json, executable identity/stamps,
// and live edition remain unchanged, and reverifying full bytes on every new
// spawn, retirement, or identity change.
func resolveInstalledAPIWorkers(
	pluginRoot string,
	packages *spa.FirstPartyPluginUI,
	lookup func(string) (string, bool),
	timeout time.Duration,
) resolvedAPIWorkers {
	if !resolveAPIClientEditionWithEnv(nil, lookup).Enabled {
		return resolvedAPIWorkers{}
	}
	if !envFlagEnabled(lookup, envAPIWorkerPersistent) {
		return resolvedAPIWorkers{
			openAPIExporter: resolveInstalledAPIOpenAPIExporter(pluginRoot, lookup, timeout),
			stepEvaluator:   resolveInstalledAPIAutomationStepEvaluator(pluginRoot, lookup, timeout),
			curlImporter:    resolveInstalledAPICurlImporter(pluginRoot, lookup, timeout),
		}
	}
	if lookup == nil {
		return resolvedAPIWorkers{}
	}
	openAPIOn := envFlagEnabled(lookup, envAPIOpenAPIWorker)
	stepOn := envFlagEnabled(lookup, envAPIAutomationStepWorker)
	curlOn := envFlagEnabled(lookup, envAPICurlImportWorker)
	if !openAPIOn && !stepOn && !curlOn {
		return resolvedAPIWorkers{}
	}
	if packages == nil && strings.TrimSpace(pluginRoot) != "" {
		packages = spa.NewFirstPartyPluginUI(pluginRoot)
	}
	if packages == nil {
		return resolvedAPIWorkers{}
	}
	// Confirm an attested worker (non-ui_only) package is active at boot.
	// Every actual worker spawn still runs VerifyAPIWorkerFresh (full byte hash).
	active, ok := packages.ResolveActive("api")
	if !ok || active == nil || active.Worker.Path == "" {
		return resolvedAPIWorkers{}
	}
	sess := newAttestedAPIPersistentSession(packages, lookup, timeout, 30*time.Second)
	out := resolvedAPIWorkers{persistent: sess}
	if openAPIOn {
		out.openAPIExporter = sess.OpenAPIExporter()
	}
	if stepOn {
		out.stepEvaluator = sess.AutomationStepEvaluator()
	}
	if curlOn {
		out.curlImporter = sess.CurlImporter()
	}
	return out
}
