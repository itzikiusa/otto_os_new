// Package meta implements public startup metadata and the live provider registry.
package meta

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"otto/internal/core"
)

const FallbackProvider = "claude"

// Host injects user environment and executable discovery. BuildSpec constructs
// a command; it never executes a provider or sources a user's shell files.
type Host struct {
	LookupEnv      func(string) (string, bool)
	ResolvesOnPath func(string) bool
}

func normalizeHost(host Host) Host {
	if host.LookupEnv == nil {
		host.LookupEnv = os.LookupEnv
	}
	if host.ResolvesOnPath == nil {
		host.ResolvesOnPath = func(program string) bool {
			if strings.Contains(program, "/") {
				return ResolvesOnPath(program, "")
			}
			path, ok := host.LookupEnv("PATH")
			return ok && ResolvesOnPath(program, path)
		}
	}
	return host
}

type ProviderSpec struct {
	Cmd               string
	Args              []string
	ResumeArgs        []string
	UpdateCommand     *string
	ModelArgs         []string
	CapturesSessionID bool
	ShellFallback     bool
}

// ProviderOverride is the settings shape. Cmd is required by parseOverrides;
// omitted args defaults to empty, while omitted/null option fields mean unset.
type ProviderOverride struct {
	Cmd           string   `json:"cmd"`
	Args          []string `json:"args,omitempty"`
	ResumeArgs    []string `json:"resume_args"`
	UpdateCommand *string  `json:"update_command"`
	ModelArgs     []string `json:"model_args"`
}

type ProviderUpdateCommand struct {
	Provider string
	Command  string
}

type CommandSpec struct {
	Program string      `json:"program"`
	Args    []string    `json:"args"`
	Cwd     *string     `json:"cwd"`
	Env     [][2]string `json:"env"`
}

type Registry struct {
	mu        sync.RWMutex
	providers map[string]ProviderSpec
	skip      bool
	disabled  map[string]struct{}
	host      Host
}

func NewRegistry(overrides any, host Host) *Registry {
	r := &Registry{host: normalizeHost(host), skip: true, disabled: map[string]struct{}{}}
	r.providers = r.buildMap(overrides, true)
	return r
}

func (r *Registry) Reload(overrides any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.providers = r.buildMap(overrides, r.skip)
}

func (r *Registry) SetSkipPermissions(skip bool, overrides any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.skip = skip
	r.providers = r.buildMap(overrides, skip)
}

func (r *Registry) SkipPermissions() bool { r.mu.RLock(); defer r.mu.RUnlock(); return r.skip }

func (r *Registry) SetDisabled(names []string) {
	disabled := make(map[string]struct{}, len(names))
	for _, name := range names {
		if name = strings.TrimSpace(name); name != "" {
			disabled[name] = struct{}{}
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.disabled = disabled
}

func (r *Registry) DisabledNames() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.disabled))
	for name := range r.disabled {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.providers))
	for name := range r.providers {
		if _, disabled := r.disabled[name]; !disabled {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

func (r *Registry) ResolveDefault(candidates []string) string {
	enabled := r.Names()
	contains := func(name string) bool {
		index := sort.SearchStrings(enabled, name)
		return index < len(enabled) && enabled[index] == name
	}
	for _, candidate := range candidates {
		if name := strings.TrimSpace(candidate); name != "" && contains(name) {
			return name
		}
	}
	if contains(FallbackProvider) {
		return FallbackProvider
	}
	if len(enabled) > 0 {
		return enabled[0]
	}
	return FallbackProvider
}

func (r *Registry) UpdateCommands() []ProviderUpdateCommand {
	r.mu.RLock()
	defer r.mu.RUnlock()
	commands := make([]ProviderUpdateCommand, 0)
	for name, spec := range r.providers {
		if spec.UpdateCommand != nil && *spec.UpdateCommand != "" {
			commands = append(commands, ProviderUpdateCommand{Provider: name, Command: *spec.UpdateCommand})
		}
	}
	sort.Slice(commands, func(i, j int) bool { return commands[i].Provider < commands[j].Provider })
	return commands
}

func (r *Registry) ModelArgsTemplate(name string) []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return copyStrings(r.providers[name].ModelArgs)
}

func (r *Registry) SupportsModel(name string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.providers[name].ModelArgs != nil
}
func (r *Registry) SupportsResume(name string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.providers[name].ResumeArgs != nil
}
func (r *Registry) CapturesSessionID(name string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.providers[name].CapturesSessionID
}
func (r *Registry) ProgramFor(name string) (string, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	spec, ok := r.providers[name]
	return spec.Cmd, ok
}

func (r *Registry) BuildSpec(provider, sid, cwd string, resume bool) (CommandSpec, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	spec, ok := r.providers[provider]
	if !ok {
		return CommandSpec{}, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("unknown provider '%s'", provider)}
	}
	template := spec.Args
	if resume {
		if spec.ResumeArgs == nil {
			return CommandSpec{}, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("provider '%s' has no resume", provider)}
		}
		template = spec.ResumeArgs
	}
	expand := func(value string) string {
		return strings.ReplaceAll(strings.ReplaceAll(value, "{sid}", sid), "{cwd}", cwd)
	}
	program := expand(spec.Cmd)
	args := make([]string, len(template))
	for i, value := range template {
		args[i] = expand(value)
	}
	if spec.ShellFallback && !r.host.ResolvesOnPath(program) {
		program, args = ShellWrapped(program, args, r.host.LookupEnv)
	}
	return CommandSpec{Program: program, Args: args, Cwd: &cwd, Env: make([][2]string, 0)}, nil
}

func (r *Registry) buildMap(overrides any, skip bool) map[string]ProviderSpec {
	shell, ok := r.host.LookupEnv("SHELL")
	if !ok {
		shell = "/bin/zsh"
	}
	home, _ := r.host.LookupEnv("HOME")
	homeArgs := []string{}
	if home != "" {
		homeArgs = append(homeArgs, "--add-dir="+home)
	}
	skipArgs, codexArgs := []string{}, []string{}
	if skip {
		skipArgs = append(skipArgs, "--dangerously-skip-permissions")
		codexArgs = append(codexArgs, "--dangerously-bypass-approvals-and-sandbox")
	}
	concat := func(groups ...[]string) []string {
		result := make([]string, 0)
		for _, group := range groups {
			result = append(result, group...)
		}
		return result
	}
	pointer := func(value string) *string { return &value }
	providers := map[string]ProviderSpec{
		"claude": {Cmd: "claude", Args: concat([]string{"--session-id", "{sid}"}, skipArgs, homeArgs), ResumeArgs: concat([]string{"--resume", "{sid}"}, skipArgs, homeArgs), UpdateCommand: pointer("claude update"), ModelArgs: []string{"--model", "{model}"}},
		"codex":  {Cmd: "codex", Args: concat(codexArgs, []string{"--search"}), ResumeArgs: concat([]string{"resume"}, codexArgs, []string{"--search", "{sid}"}), UpdateCommand: pointer("codex update"), ModelArgs: []string{"--model", "{model}"}, CapturesSessionID: true},
		"agy":    {Cmd: "agy", Args: concat(skipArgs, []string{"--add-dir={cwd}"}, homeArgs), ResumeArgs: concat([]string{"--conversation", "{sid}"}, skipArgs, []string{"--add-dir={cwd}"}, homeArgs), UpdateCommand: pointer("agy update"), ModelArgs: []string{"--model", "{model}"}, CapturesSessionID: true},
		"shell":  {Cmd: shell, Args: []string{"-l"}},
	}
	if overrides != nil {
		parsed, ok := parseOverrides(overrides)
		if !ok {
			slog.Warn("ignoring malformed provider registry override")
			return providers
		}
		for name, override := range parsed {
			update := override.UpdateCommand
			if update != nil && strings.TrimSpace(*update) == "" {
				update = nil
			}
			modelArgs := override.ModelArgs
			if len(modelArgs) == 0 {
				modelArgs = nil
			}
			providers[name] = ProviderSpec{Cmd: override.Cmd, Args: override.Args, ResumeArgs: override.ResumeArgs, UpdateCommand: update, ModelArgs: modelArgs, ShellFallback: true}
		}
	}
	return providers
}

func parseOverrides(value any) (map[string]ProviderOverride, bool) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, false
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &entries); err != nil || entries == nil {
		return nil, false
	}
	parsed := make(map[string]ProviderOverride, len(entries))
	for name, raw := range entries {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
			return nil, false
		}
		cmd, present := fields["cmd"]
		if !present || isNull(cmd) {
			return nil, false
		}
		var override ProviderOverride
		if err := json.Unmarshal(cmd, &override.Cmd); err != nil {
			return nil, false
		}
		override.Args = make([]string, 0)
		for _, key := range []string{"args", "resume_args", "model_args"} {
			if field, exists := fields[key]; exists {
				if isNull(field) {
					if key == "args" {
						return nil, false
					}
					continue
				}
				array, err := parseStringArray(field)
				if err != nil {
					return nil, false
				}
				switch key {
				case "args":
					override.Args = array
				case "resume_args":
					override.ResumeArgs = array
				case "model_args":
					override.ModelArgs = array
				}
			}
		}
		if field, exists := fields["update_command"]; exists {
			if err := json.Unmarshal(field, &override.UpdateCommand); err != nil {
				return nil, false
			}
		}
		parsed[name] = override
	}
	return parsed, true
}

func parseStringArray(raw []byte) ([]string, error) {
	if isNull(raw) {
		return nil, fmt.Errorf("expected a string array")
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, err
	}
	result := make([]string, len(entries))
	for i, entry := range entries {
		if isNull(entry) {
			return nil, fmt.Errorf("expected a string")
		}
		if err := json.Unmarshal(entry, &result[i]); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func isNull(raw []byte) bool { return bytes.Equal(bytes.TrimSpace(raw), []byte("null")) }
func copyStrings(values []string) []string {
	if values == nil {
		return nil
	}
	return append(make([]string, 0, len(values)), values...)
}

// LoadRegistry matches boot/build.rs provider_registry: malformed typed values
// use the same defaults, while settings I/O errors retain their operation name.
func LoadRegistry(ctx context.Context, settings SettingsReader, host Host) (*Registry, error) {
	overrides, err := settings.Get(ctx, "providers")
	if err != nil {
		return nil, fmt.Errorf("read providers setting: %w", err)
	}
	r := NewRegistry(overrides, host)
	value, err := settings.Get(ctx, "agent_skip_permissions")
	if err != nil {
		return nil, fmt.Errorf("read agent_skip_permissions setting: %w", err)
	}
	skip, ok := value.(bool)
	if !ok {
		skip = true
	}
	r.SetSkipPermissions(skip, overrides)
	value, err = settings.Get(ctx, "disabled_providers")
	if err != nil {
		return nil, fmt.Errorf("read disabled_providers setting: %w", err)
	}
	encoded, encodeErr := json.Marshal(value)
	var disabled []string
	if encodeErr == nil {
		if names, parseErr := parseStringArray(encoded); parseErr == nil {
			disabled = names
		}
	}
	r.SetDisabled(disabled)
	return r, nil
}

func ResolveProvider(candidates []string) string {
	for _, candidate := range candidates {
		if name := strings.TrimSpace(candidate); name != "" {
			return name
		}
	}
	return FallbackProvider
}
func WorkspaceDefault(settings any) string {
	if object, ok := settings.(map[string]any); ok {
		return GlobalDefault(object["default_provider"])
	}
	return ""
}
func GlobalDefault(value any) string { name, _ := value.(string); return name }

// ResolvesOnPath uses Unix executable file bits, not shell aliases/functions.
func ResolvesOnPath(program, path string) bool {
	isExecutable := func(candidate string) bool {
		info, err := os.Stat(candidate)
		return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0
	}
	if strings.Contains(program, "/") {
		return isExecutable(program)
	}
	directories := filepath.SplitList(path)
	if path == "" {
		directories = []string{""}
	}
	for _, directory := range directories {
		if isExecutable(filepath.Join(directory, program)) {
			return true
		}
	}
	return false
}

func ShellWrapped(program string, args []string, lookup func(string) (string, bool)) (string, []string) {
	shell, ok := lookup("SHELL")
	if !ok || strings.TrimSpace(shell) == "" {
		shell = "/bin/zsh"
	}
	wrapped := []string{"-ilc", program + ` "$@"`, program}
	wrapped = append(wrapped, args...)
	return shell, wrapped
}
