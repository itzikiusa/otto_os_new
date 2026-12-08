package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCandidateUIRequiresTheEmbeddedScopeDigests(t *testing.T) {
	const slug = "threads"
	hash := strings.Repeat("a", 64)
	other := strings.Repeat("b", 64)
	span := map[string]*string{"svelte/internal/client": nil, "@otto/host/router": &hash}
	expected := hostUIScope{Schema: 1, uiABIInputs: uiABIInputs{
		NPMLock: hash, Design: map[string]string{"app.css": hash}, Host: span,
	}}
	abi := &hostUIABI{Schema: 1, Plugins: map[string]hostUIScope{slug: expected}}

	for _, test := range []struct {
		name string
		edit func(*hostCandidateUI)
		ok   bool
	}{
		{"matching scope", func(m *hostCandidateUI) {}, true},
		{"different npm lock", func(m *hostCandidateUI) { m.Source.NPMLock = other }, false},
		{"extra design input", func(m *hostCandidateUI) { m.Source.Design["tokens.css"] = hash }, false},
		{"changed host input", func(m *hostCandidateUI) { m.Source.Host["@otto/host/router"] = &other }, false},
		{"absent null peer", func(m *hostCandidateUI) { delete(m.Source.Host, "svelte/internal/client") }, false},
		{"missing module list", func(m *hostCandidateUI) { m.HostModules = nil }, false},
		{"undeclared host module", func(m *hostCandidateUI) { m.HostModules = append(m.HostModules, "unhosted") }, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			manifest := hostCandidateUI{Schema: 1, Plugin: slug, HostModules: []string{"svelte/internal/client", "@otto/host/router"},
				Source: uiABIInputs{NPMLock: hash, Design: map[string]string{"app.css": hash},
					Host: map[string]*string{"svelte/internal/client": nil, "@otto/host/router": &hash}},
				Routes: map[string]uiEntry{slug: {File: "page.mjs", Export: "default"}}}
			test.edit(&manifest)
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "ui"), 0700); err != nil {
				t.Fatal(err)
			}
			manifestHash := storeHostUIFixture(t, filepath.Join(dir, uiManifest), manifest)
			descriptorHash := storeHostUIFixture(t, filepath.Join(dir, packageManifest), uiOnlyDescriptor{UI: uiManifestEntry{Manifest: uiManifest, SHA256: manifestHash}})
			selection := &packageSelection{Manifest: packageManifest, SHA256: descriptorHash}
			err := abi.check(dir, slug, selection)
			if test.ok && err != nil || !test.ok && !errors.Is(err, errIncompatibleHostUI) {
				t.Fatalf("matching=%v: %v", test.ok, err)
			}
			// A host without this compiled scope keeps the legacy selection path.
			if err := abi.check(dir, "git", selection); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCandidateUIRequiresCanonicalRoutesAndDependentEmbeds(t *testing.T) {
	hash := strings.Repeat("a", 64)
	scope := hostUIScope{Schema: 1, uiABIInputs: uiABIInputs{
		NPMLock: hash, Design: map[string]string{}, Host: map[string]*string{},
	}}
	defaultEntry := uiEntry{File: "page.mjs", Export: "default"}
	namedEntry := uiEntry{File: "page.mjs", Export: "named"}
	for _, test := range []struct {
		name, slug string
		routes     map[string]uiEntry
		embeds     map[string]uiEntry
		ok         bool
	}{
		{"single canonical route", "threads", map[string]uiEntry{"threads": defaultEntry}, nil, true},
		{"no routes", "threads", nil, nil, false},
		{"wrong named export", "threads", map[string]uiEntry{"threads": namedEntry}, nil, false},
		{"extra route", "threads", map[string]uiEntry{"threads": defaultEntry, "other": defaultEntry}, nil, false},
		{"different route", "threads", map[string]uiEntry{"other": defaultEntry}, nil, false},
		{"exact alias", "skills-lab", map[string]uiEntry{"skills-eval": defaultEntry}, nil, true},
		{"plugin slug is not its route", "skills-lab", map[string]uiEntry{"skills-lab": defaultEntry}, nil, false},
		{"all room routes", "rooms", map[string]uiEntry{"rooms": defaultEntry, "room": defaultEntry, "room-host": defaultEntry}, nil, true},
		{"missing room deep link", "rooms", map[string]uiEntry{"rooms": defaultEntry, "room": defaultEntry}, nil, false},
		{"workflow embeds", "workflows", map[string]uiEntry{"workflows": defaultEntry, "loops": defaultEntry}, map[string]uiEntry{"workflow-step-conversation": defaultEntry}, true},
		{"missing workflow embed", "workflows", map[string]uiEntry{"workflows": defaultEntry, "loops": defaultEntry}, nil, false},
		{"wrong personal agent named embed", "personal-agents", map[string]uiEntry{"personal-agents": defaultEntry, "scheduled-tasks": defaultEntry}, map[string]uiEntry{"personal-agent-edit-sheet": defaultEntry, "personal-agent-k8s-watchdog-marker": defaultEntry}, false},
		{"personal agent embeds", "personal-agents", map[string]uiEntry{"personal-agents": defaultEntry, "scheduled-tasks": defaultEntry}, map[string]uiEntry{"personal-agent-edit-sheet": defaultEntry, "personal-agent-k8s-watchdog-marker": {File: "marker.mjs", Export: "K8S_WATCHDOG_MARK"}}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			manifest := hostCandidateUI{Schema: 1, Plugin: test.slug, HostModules: []string{},
				Source: scope.uiABIInputs, Routes: test.routes, Embeds: test.embeds}
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "ui"), 0700); err != nil {
				t.Fatal(err)
			}
			manifestHash := storeHostUIFixture(t, filepath.Join(dir, uiManifest), manifest)
			descriptorHash := storeHostUIFixture(t, filepath.Join(dir, packageManifest), uiOnlyDescriptor{UI: uiManifestEntry{Manifest: uiManifest, SHA256: manifestHash}})
			selection := &packageSelection{Manifest: packageManifest, SHA256: descriptorHash}
			abi := &hostUIABI{Schema: 1, Plugins: map[string]hostUIScope{test.slug: scope}}
			err := abi.check(dir, test.slug, selection)
			if test.ok && err != nil || !test.ok && !errors.Is(err, errIncompatibleHostUI) {
				t.Fatalf("matching=%v: %v", test.ok, err)
			}
			var legacy *hostUIABI
			if err := legacy.check(dir, test.slug, selection); err != nil {
				t.Fatalf("legacy without embedded receipt: %v", err)
			}
		})
	}
}

func storeHostUIFixture(t *testing.T, path string, value any) string {
	t.Helper()
	body, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(body))
}

func TestCompiledStrictUIRequiresItsDeclaredEmbedsBeforeActivation(t *testing.T) {
	const slug = "connectors"
	const required = `"requiredEmbeds":{"confirmSqlRun":{"source":"modules/database/destructive-gate.ts","export":"confirmRun"}}`
	hash := strings.Repeat("a", 64)
	receipt := func(schema int, withRequired bool) string {
		hints := ""
		if withRequired {
			hints = "," + required
		}
		return fmt.Sprintf(`{"schema":%d,"plugins":{"connectors":{"schema":1,"npmLockSha256":"%s","designInputs":{},"hostInputs":{}%s}}}`, schema, hash, hints)
	}
	legacy, err := readHostUIABI(strings.NewReader(receipt(1, false)))
	if err != nil {
		t.Fatal(err)
	}
	strict, err := readHostUIABI(strings.NewReader(receipt(2, true)))
	if err != nil {
		t.Fatalf("read compiled strict scope: %v", err)
	}
	if _, err := readHostUIABI(strings.NewReader(receipt(1, true))); err == nil {
		t.Fatal("strict requirements appeared in legacy schema")
	}
	for _, test := range []struct {
		name, source, exported string
		ok                     bool
	}{
		{"expected source and export", "modules/database/destructive-gate.ts", "confirmRun", true},
		{"required embed missing", "", "", false},
		{"wrong source", "modules/database/query-settings.ts", "confirmRun", false},
		{"wrong export", "modules/database/destructive-gate.ts", "default", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "ui"), 0700); err != nil {
				t.Fatal(err)
			}
			embeds := map[string]any{}
			if test.source != "" {
				embeds["confirmSqlRun"] = map[string]string{"file": "confirm-sql-run.mjs", "source": test.source, "export": test.exported}
			}
			manifest := map[string]any{
				"schema": 1, "plugin": slug, "hostModules": []string{},
				"source": map[string]any{"npmLockSha256": hash, "designInputs": map[string]string{}, "hostInputs": map[string]string{}},
				"routes": map[string]uiEntry{
					"connections": {File: "connections.mjs", Export: "default"},
					"database":    {File: "database.mjs", Export: "default"},
					"brokers":     {File: "brokers.mjs", Export: "default"},
				},
				"embeds": embeds,
			}
			manifestHash := storeHostUIFixture(t, filepath.Join(dir, uiManifest), manifest)
			descriptorHash := storeHostUIFixture(t, filepath.Join(dir, packageManifest), uiOnlyDescriptor{
				UI: uiManifestEntry{Manifest: uiManifest, SHA256: manifestHash},
			})
			selection := &packageSelection{Manifest: packageManifest, SHA256: descriptorHash}
			if err := legacy.check(dir, slug, selection); err != nil {
				t.Fatalf("ordinary host must keep accepting this candidate: %v", err)
			}
			err := strict.check(dir, slug, selection)
			if test.ok && err != nil || !test.ok && !errors.Is(err, errIncompatibleHostUI) {
				t.Fatalf("compatible=%v: %v", test.ok, err)
			}
		})
	}
}

func TestVersionedDesignSDKCompatibility(t *testing.T) {
	const slug = "threads"
	legacy := strings.Repeat("a", 64)
	revised := strings.Repeat("b", 64)
	hostReceipt := func(sdk string) string {
		return fmt.Sprintf(`{"schema":1,"plugins":{"threads":{"schema":1,%s"npmLockSha256":%q,"designInputs":{"app.css":%q,"lib/tokens.css":%q},"hostInputs":{"@otto/host/lib/components/PageHeader.svelte":%q}}}}`,
			sdk, legacy, legacy, legacy, legacy)
	}
	hostLegacy, err := readHostUIABI(strings.NewReader(hostReceipt("")))
	if err != nil {
		t.Fatal(err)
	}
	hostV1, err := readHostUIABI(strings.NewReader(hostReceipt(`"designSdk":1,`)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := readHostUIABI(strings.NewReader(hostReceipt(`"designSdk":2,`))); err == nil {
		t.Fatal("unsupported host SDK version accepted")
	}
	for _, test := range []struct {
		name, sdk, design string
		abi               *hostUIABI
		ok                bool
	}{
		{"legacy artifact matches the exposed legacy hashes", "", legacy, hostV1, true},
		{"legacy artifact still rejects changed raw hashes", "", revised, hostV1, false},
		{"v1 artifact accepts different raw design provenance", `"designSdk":1,`, revised, hostV1, true},
		{"v1 artifact requires host support even with equal hashes", `"designSdk":1,`, legacy, hostLegacy, false},
		{"v2 artifact cannot activate on v1", `"designSdk":2,`, legacy, hostV1, false},
		{"explicit null is not a legacy marker", `"designSdk":null,`, legacy, hostV1, false},
		{"v1 provenance still requires hashes", `"designSdk":1,`, "unhashed", hostV1, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "ui"), 0700); err != nil {
				t.Fatal(err)
			}
			manifest := json.RawMessage(fmt.Sprintf(`{"schema":1,"plugin":"threads","hostModules":["@otto/host/lib/components/PageHeader.svelte"],"routes":{"threads":{"file":"threads.mjs","export":"default"}},"source":{%s"npmLockSha256":%q,"designInputs":{"app.css":%q,"lib/tokens.css":%q},"hostInputs":{"@otto/host/lib/components/PageHeader.svelte":%q}}}`, test.sdk, legacy, test.design, legacy, legacy))
			manifestHash := storeHostUIFixture(t, filepath.Join(dir, uiManifest), manifest)
			descriptorHash := storeHostUIFixture(t, filepath.Join(dir, packageManifest), uiOnlyDescriptor{
				UI: uiManifestEntry{Manifest: uiManifest, SHA256: manifestHash},
			})
			selection := &packageSelection{Manifest: packageManifest, SHA256: descriptorHash}
			err := test.abi.check(dir, slug, selection)
			if test.ok && err != nil || !test.ok && !errors.Is(err, errIncompatibleHostUI) {
				t.Fatalf("compatible=%v: %v", test.ok, err)
			}
		})
	}
}
