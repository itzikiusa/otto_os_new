package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
)

const maxHostUIABIBytes = 4 * 1024 * 1024
const designSDKVersion = "1"

var errIncompatibleHostUI = errors.New("plugin UI is incompatible with this embedded Otto UI")

type uiABIInputs struct {
	NPMLock   string             `json:"npmLockSha256"`
	DesignSDK json.RawMessage    `json:"designSdk,omitempty"`
	Design    map[string]string  `json:"designInputs"`
	Host      map[string]*string `json:"hostInputs"`
}

func validDesignProvenance(design map[string]string) bool {
	return len(design) == 2 &&
		sha256Pattern.MatchString(design["app.css"]) &&
		sha256Pattern.MatchString(design["lib/tokens.css"])
}

func (candidate uiABIInputs) matchesDesign(host uiABIInputs) bool {
	if candidate.DesignSDK == nil {
		return maps.Equal(candidate.Design, host.Design)
	}
	return string(candidate.DesignSDK) == designSDKVersion &&
		string(host.DesignSDK) == designSDKVersion && validDesignProvenance(candidate.Design)
}

type hostUIEmbedRequirement struct {
	Source string `json:"source"`
	Export string `json:"export"`
}

type hostUIScope struct {
	Schema int `json:"schema"`
	uiABIInputs
	RequiredEmbeds map[string]hostUIEmbedRequirement `json:"requiredEmbeds,omitempty"`
}

type hostCandidateUI struct {
	Schema      int                `json:"schema"`
	Plugin      string             `json:"plugin"`
	HostModules []string           `json:"hostModules"`
	Source      uiABIInputs        `json:"source"`
	Routes      map[string]uiEntry `json:"routes"`
	Embeds      map[string]uiEntry `json:"embeds"`
}

type hostUIABI struct {
	Schema  int                    `json:"schema"`
	Plugins map[string]hostUIScope `json:"plugins"`
}

func readHostUIABI(input io.Reader) (*hostUIABI, error) {
	body, err := io.ReadAll(io.LimitReader(input, maxHostUIABIBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read embedded host UI ABI: %w", err)
	}
	var abi hostUIABI
	if len(body) > maxHostUIABIBytes || json.Unmarshal(body, &abi) != nil || (abi.Schema != 1 && abi.Schema != 2) || abi.Plugins == nil {
		return nil, errors.New("invalid embedded host UI ABI receipt")
	}
	hasRequiredEmbeds := false
	for _, scope := range abi.Plugins {
		if scope.Schema != 1 || !sha256Pattern.MatchString(scope.NPMLock) || scope.Design == nil || scope.Host == nil {
			return nil, errors.New("invalid embedded host UI ABI scope")
		}
		if scope.DesignSDK != nil &&
			(string(scope.DesignSDK) != designSDKVersion || !validDesignProvenance(scope.Design)) {
			return nil, errors.New("invalid embedded host design SDK receipt")
		}
		for name, requirement := range scope.RequiredEmbeds {
			hasRequiredEmbeds = true
			if name == "" || !safePath(requirement.Source) || requirement.Export == "" {
				return nil, errors.New("invalid embedded host UI embed requirement")
			}
		}
	}
	// A strict receipt uses a distinct schema so older catalog helpers refuse
	// the receipt instead of silently ignoring compiled requirements.
	if hasRequiredEmbeds != (abi.Schema == 2) {
		return nil, errors.New("invalid embedded host UI ABI requirement schema")
	}
	return &abi, nil
}

// Called after the package has been staged and verified, before publication of
// the selection marker. The descriptor ties the ABI check to the same UI bytes
// the launcher will serve. A host may only have compiled scopes for some slugs.
func (abi *hostUIABI) check(dir, slug string, selection *packageSelection) error {
	if abi == nil {
		return nil
	}
	host, exists := abi.Plugins[slug]
	if !exists {
		return nil
	}
	if selection == nil || selection.Manifest != packageManifest {
		return errIncompatibleHostUI
	}
	data, err := readRegular(filepath.Join(dir, packageManifest), maxDescriptorSize)
	if err != nil {
		return err
	}
	var descriptor struct {
		UI uiManifestEntry `json:"ui"`
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != selection.SHA256 || json.Unmarshal(data, &descriptor) != nil ||
		descriptor.UI.Manifest != uiManifest {
		return errors.New("candidate descriptor changed before checking the host UI ABI")
	}
	data, err = readRegular(filepath.Join(dir, uiManifest), maxManifestBytes)
	if err != nil {
		return err
	}
	var manifest hostCandidateUI
	if fmt.Sprintf("%x", sha256.Sum256(data)) != descriptor.UI.SHA256 || json.Unmarshal(data, &manifest) != nil {
		return errors.New("candidate manifest changed before checking the host UI ABI")
	}
	if manifest.Schema != 1 || manifest.Plugin != slug || manifest.HostModules == nil || manifest.Source.NPMLock != host.NPMLock ||
		!manifest.Source.matchesDesign(host.uiABIInputs) || !manifest.hasRequiredEntries(slug) {
		return errIncompatibleHostUI
	}
	for name, want := range host.RequiredEmbeds {
		entry := manifest.Embeds[name]
		if entry.Source != want.Source || entry.Export != want.Export {
			return errIncompatibleHostUI
		}
	}
	for _, module := range manifest.HostModules {
		want, known := host.Host[module]
		got, present := manifest.Source.Host[module]
		if !known || !present || (want == nil) != (got == nil) || (want != nil && *want != *got) {
			return errIncompatibleHostUI
		}
	}
	return nil
}

// Mirror the page aliases and dependent embeds in installedPluginUiRoutes.ts.
// Other configured plugins expose one page with the same name as the slug.
var installedUIRouteAliases = map[string][]string{
	"agents":          {"agents", "s"},
	"connectors":      {"connections", "database", "brokers"},
	"ide":             {"ide", "workbench"},
	"personal-agents": {"personal-agents", "scheduled-tasks"},
	"rooms":           {"rooms", "room", "room-host"},
	"skills-lab":      {"skills-eval"},
	"workflows":       {"workflows", "loops"},
}

var installedUIDependentEmbeds = map[string]map[string]string{
	"workflows": {"workflow-step-conversation": "default"},
	"personal-agents": {
		"personal-agent-edit-sheet":          "default",
		"personal-agent-k8s-watchdog-marker": "K8S_WATCHDOG_MARK",
	},
}

// The package verifier has already checked the entry files and their digests.
func (manifest *hostCandidateUI) hasRequiredEntries(slug string) bool {
	routes, hasAliases := installedUIRouteAliases[slug]
	if !hasAliases {
		routes = []string{slug}
	}
	if len(manifest.Routes) != len(routes) {
		return false
	}
	for _, route := range routes {
		if manifest.Routes[route].Export != "default" {
			return false
		}
	}
	for name, export := range installedUIDependentEmbeds[slug] {
		if manifest.Embeds[name].Export != export {
			return false
		}
	}
	return true
}
