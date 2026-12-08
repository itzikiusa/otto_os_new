package protocol

import (
	"encoding/json"
	"fmt"
	"otto/internal/serdejson"
	"strconv"
	"strings"
	"time"
)

const (
	HostAPIPath         = "/api/v1/plugin-host"
	PluginAPIPath       = "/api/v1/plugins"
	RequestBodyLimit    = 16 * 1024 * 1024
	ResponseBodyLimit   = 64 * 1024 * 1024
	ProxyConnectTimeout = 2 * time.Second
	ProxyTimeout        = 60 * time.Second
	// ClaudeNoProgressWindow is reset on progress by the Claude PTY runtime.
	ClaudeNoProgressWindow = 180 * time.Second
	// ClaudeRunTimeout is retained as an API alias; it is not a wall deadline.
	ClaudeRunTimeout = ClaudeNoProgressWindow
	CodexRunTimeout  = 600 * time.Second
	UserIDHeader     = "X-Otto-User"
	UserNameHeader   = "X-Otto-User-Name"
)

// RequiredCapability is the source's exact GET-versus-other-method rule.
// Authentication, token scope, root bypass and grants remain middleware work.
func RequiredCapability(method string) string {
	if method == "GET" {
		return "view"
	}
	return "edit"
}

// Environment holds reserved child-process values. The supervisor owns cwd,
// port allocation, host URL construction and stable data directory creation.
type Environment struct {
	Slug    string
	Port    int
	Token   string
	HostAPI string
	DataDir string
}

// Apply overlays reserved variables without changing unrelated inherited
// settings (including a separately supplied Team Performance daemon token).
func (e Environment) Apply(inherited []string) ([]string, error) {
	if !ValidSlug(e.Slug) {
		return nil, fmt.Errorf("invalid plugin slug %q", e.Slug)
	}
	if e.Port < 1 || e.Port > 65535 {
		return nil, fmt.Errorf("plugin port must be allocated in 1..65535")
	}
	keys := []string{"OTTO_PLUGIN_SLUG", "OTTO_PLUGIN_PORT", "OTTO_PLUGIN_TOKEN", "OTTO_HOST_API", "OTTO_PLUGIN_DATA_DIR"}
	vals := []string{e.Slug, strconv.Itoa(e.Port), e.Token, e.HostAPI, e.DataDir}
	reserved := make(map[string]bool, len(keys))
	for i, key := range keys {
		reserved[key] = true
		if strings.ContainsRune(vals[i], 0) {
			return nil, fmt.Errorf("%s contains NUL", key)
		}
	}
	out := make([]string, 0, len(inherited)+len(keys))
	for _, entry := range inherited {
		key, _, _ := strings.Cut(entry, "=")
		if !reserved[key] {
			out = append(out, entry)
		}
	}
	for i, key := range keys {
		out = append(out, key+"="+vals[i])
	}
	return out, nil
}

// Record is the registry response. The host bearer is intentionally absent
// from JSON even when returning full records to an administrator.
type Record struct {
	Slug        string   `json:"slug"`
	Name        string   `json:"name"`
	Icon        string   `json:"icon"`
	Version     string   `json:"version"`
	Description string   `json:"description"`
	Source      string   `json:"source"`
	Exec        []string `json:"exec"`
	UIDir       *string  `json:"ui_dir"`
	Health      string   `json:"health"`
	Enabled     bool     `json:"enabled"`
	Token       string   `json:"-"`
	InstalledAt string   `json:"installed_at"`
}

type AdminRecord struct {
	Record
	Running   bool    `json:"running"`
	LastError *string `json:"last_error"`
}

type Nav struct {
	Slug    string `json:"slug"`
	Name    string `json:"name"`
	Icon    string `json:"icon"`
	HasUI   bool   `json:"has_ui"`
	Running bool   `json:"running"`
}

type InstallRequest struct {
	Source string `json:"source"`
}

type HostRepo struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Path      string  `json:"path"`
	RemoteURL *string `json:"remote_url"`
}

type HostJiraAccount struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	BaseURL string `json:"base_url"`
	Email   string `json:"email"`
}

// HostJiraCredentials must only be returned over the authenticated host API.
type HostJiraCredentials struct {
	BaseURL string `json:"base_url"`
	Email   string `json:"email"`
	Token   string `json:"token"`
}

type AgentRunRequest struct {
	Prompt   string  `json:"prompt"`
	Cwd      *string `json:"cwd,omitempty"`
	Model    *string `json:"model,omitempty"`
	Provider *string `json:"provider,omitempty"`
}

// AgentRunSchema is shared by the direct codec and the real HTTP extractor.
func AgentRunSchema() serdejson.Schema {
	return serdejson.Schema{Name: "AgentRunReq", Fields: []serdejson.Field{
		{Name: "prompt", Kind: serdejson.String, Required: true},
		{Name: "cwd", Kind: serdejson.String, Nullable: true, Default: true},
		{Name: "model", Kind: serdejson.String, Nullable: true, Default: true},
		{Name: "provider", Kind: serdejson.String, Nullable: true, Default: true},
	}}
}
func ParseAgentRunRequest(data []byte) (AgentRunRequest, error) {
	fields, invalid := serdejson.Parse(data, AgentRunSchema())
	if invalid != nil {
		return AgentRunRequest{}, fmt.Errorf("%s", invalid.Plain())
	}
	var req AgentRunRequest
	for _, f := range []struct {
		name   string
		target any
	}{
		{"prompt", &req.Prompt}, {"cwd", &req.Cwd}, {"model", &req.Model}, {"provider", &req.Provider},
	} {
		if raw, ok := fields[f.name]; ok {
			if e := json.Unmarshal(raw, f.target); e != nil {
				return AgentRunRequest{}, e
			}
		}
	}
	return req, nil
}

type AgentRunResponse struct {
	Text string `json:"text"`
}

// ThemeMessage and InitMessage describe the parent-to-iframe postMessage ABI.
// The runtime must validate slug, destination origin and source window itself.
type ThemeMessage struct {
	Type          string            `json:"type"`
	Theme         map[string]string `json:"theme"`
	ThemeName     string            `json:"themeName"`
	Scheme        string            `json:"scheme"`
	Dir           string            `json:"dir"`
	ReducedMotion bool              `json:"reducedMotion"`
}

type InitMessage struct {
	ThemeMessage
	Slug      string   `json:"slug"`
	APIBase   string   `json:"apiBase"`
	Token     *string  `json:"token"`
	Providers []string `json:"providers"`
}
