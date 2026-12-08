package swarm

import (
	"embed"
	"fmt"
	"log/slog"
	"sort"

	"go.yaml.in/yaml/v3"
)

const DefaultMaxTotalRuns int64 = 3000
const DefaultMaxRuntimeSecs int64 = 4 * 60 * 60
const DefaultMaxAttempts int64 = 3

type SwarmPreset struct {
	Slug                string        `json:"slug"`
	Name                string        `json:"name"`
	Description         string        `json:"description"`
	MaxParallelSessions int64         `json:"max_parallel_sessions"`
	MaxTotalRuns        *int64        `json:"max_total_runs"`
	MaxRuntimeSecs      *int64        `json:"max_runtime_secs"`
	MaxCostUSD          *float64      `json:"max_cost_usd"`
	MaxAttempts         *int64        `json:"max_attempts"`
	Agents              []PresetAgent `json:"agents"`
}
type presetProject struct {
	Name        string  `yaml:"name"`
	Description string  `yaml:"description"`
	Goal        *string `yaml:"goal"`
}
type presetSkill struct {
	Name    string `yaml:"name"`
	MustUse bool   `yaml:"must_use"`
}
type presetAgent struct {
	Key            string        `yaml:"key"`
	Name           string        `yaml:"name"`
	Title          string        `yaml:"title"`
	Provider       string        `yaml:"provider"`
	ReportsTo      *string       `yaml:"reports_to"`
	Specialization string        `yaml:"specialization"`
	Soul           string        `yaml:"soul"`
	Scope          string        `yaml:"scope"`
	Avatar         string        `yaml:"avatar"`
	Skills         []presetSkill `yaml:"skills"`
	Schedule       any           `yaml:"schedule"`
}
type presetDefinition struct {
	Slug                string          `yaml:"slug"`
	Name                string          `yaml:"name"`
	Description         string          `yaml:"description"`
	MaxParallelSessions int64           `yaml:"max_parallel_sessions"`
	MaxTotalRuns        *int64          `yaml:"max_total_runs"`
	MaxRuntimeSecs      *int64          `yaml:"max_runtime_secs"`
	MaxCostUSD          *float64        `yaml:"max_cost_usd"`
	MaxAttempts         *int64          `yaml:"max_attempts"`
	Projects            []presetProject `yaml:"projects"`
	Agents              []presetAgent   `yaml:"agents"`
}

//go:embed assets/presets/*.yaml
var presetFiles embed.FS

func nodeFields(n *yaml.Node) map[string]*yaml.Node {
	out := map[string]*yaml.Node{}
	if n.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(n.Content); i += 2 {
			out[n.Content[i].Value] = n.Content[i+1]
		}
	}
	return out
}
func requiredYAML(fields map[string]*yaml.Node, names ...string) error {
	for _, name := range names {
		n := fields[name]
		if n == nil {
			return fmt.Errorf("missing field `%s`", name)
		}
		if n.Tag == "!!null" {
			return fmt.Errorf("invalid null for `%s`", name)
		}
	}
	return nil
}
func nonnullYAML(fields map[string]*yaml.Node, names ...string) error {
	for _, name := range names {
		if n := fields[name]; n != nil && n.Tag == "!!null" {
			return fmt.Errorf("invalid null for `%s`", name)
		}
	}
	return nil
}

// Presets are the fixed embedded source YAML assets, not a user YAML import
// format. Missing nullable guardrails take source defaults; explicit null clears.
func parsePreset(raw []byte) (presetDefinition, error) {
	runs, runtime, attempts := DefaultMaxTotalRuns, DefaultMaxRuntimeSecs, DefaultMaxAttempts
	out := presetDefinition{MaxParallelSessions: 3, MaxTotalRuns: &runs, MaxRuntimeSecs: &runtime, MaxAttempts: &attempts, Projects: []presetProject{}, Agents: []presetAgent{}}
	var doc yaml.Node
	if e := yaml.Unmarshal(raw, &doc); e != nil {
		return out, e
	}
	if len(doc.Content) != 1 {
		return out, fmt.Errorf("missing preset document")
	}
	fields := nodeFields(doc.Content[0])
	if e := requiredYAML(fields, "slug", "name", "description", "agents"); e != nil {
		return out, e
	}
	if e := nonnullYAML(fields, "max_parallel_sessions", "projects"); e != nil {
		return out, e
	}
	if agents := fields["agents"]; agents != nil {
		for _, node := range agents.Content {
			f := nodeFields(node)
			if e := requiredYAML(f, "key", "name", "title", "provider"); e != nil {
				return out, e
			}
			if e := nonnullYAML(f, "specialization", "soul", "scope", "avatar", "skills"); e != nil {
				return out, e
			}
			if skills := f["skills"]; skills != nil {
				for _, skill := range skills.Content {
					sf := nodeFields(skill)
					if e := requiredYAML(sf, "name"); e != nil {
						return out, e
					}
					if e := nonnullYAML(sf, "must_use"); e != nil {
						return out, e
					}
				}
			}
		}
	}
	if projects := fields["projects"]; projects != nil {
		for _, node := range projects.Content {
			f := nodeFields(node)
			if e := requiredYAML(f, "name"); e != nil {
				return out, e
			}
			if e := nonnullYAML(f, "description"); e != nil {
				return out, e
			}
		}
	}
	if e := doc.Decode(&out); e != nil {
		return out, e
	}
	return out, nil
}
func parsePresets() []presetDefinition {
	files, e := presetFiles.ReadDir("assets/presets")
	if e != nil {
		panic(e)
	}
	out := []presetDefinition{}
	for _, file := range files {
		if file.IsDir() {
			continue
		}
		raw, e := presetFiles.ReadFile("assets/presets/" + file.Name())
		if e != nil {
			panic(e)
		}
		p, e := parsePreset(raw)
		if e != nil {
			slog.Warn("swarm preset parse", "error", e)
			continue
		}
		out = append(out, p)
	}
	return out
}
func ListPresets() []SwarmPreset {
	out := []SwarmPreset{}
	for _, p := range parsePresets() {
		agents := make([]PresetAgent, 0, len(p.Agents))
		for _, a := range p.Agents {
			agents = append(agents, PresetAgent{Key: a.Key, Name: a.Name, Title: a.Title, ReportsTo: a.ReportsTo, Provider: a.Provider, Specialization: a.Specialization})
		}
		out = append(out, SwarmPreset{Slug: p.Slug, Name: p.Name, Description: p.Description, MaxParallelSessions: p.MaxParallelSessions, MaxTotalRuns: p.MaxTotalRuns, MaxRuntimeSecs: p.MaxRuntimeSecs, MaxCostUSD: p.MaxCostUSD, MaxAttempts: p.MaxAttempts, Agents: agents})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
func mapProvider(provider string, available []string, fallback string) string {
	for _, p := range available {
		if p == provider {
			return provider
		}
	}
	return fallback
}
