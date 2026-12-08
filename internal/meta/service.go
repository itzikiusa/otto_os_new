package meta

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"otto/internal/auth"
)

const APIVersion uint32 = 1

var detectedTools = [...]string{"claude", "codex", "agy", "git", "clickhouse"}

type Response struct {
	Version             string             `json:"version"`
	APIVersion          uint32             `json:"api_version"`
	NeedsOnboarding     bool               `json:"needs_onboarding"`
	DesktopDefaultRoute *string            `json:"desktop_default_route,omitempty"`
	FirstPartyProfile   *FirstPartyProfile `json:"first_party_profile,omitempty"`
	NetworkListener     bool               `json:"network_listener"`
	Tools               []ToolStatus       `json:"tools"`
	Providers           []string           `json:"providers"`
	DefaultProvider     *string            `json:"default_provider"`
	ModelFlags          map[string]bool    `json:"model_flags"`
	AltLoopbackBase     *string            `json:"alt_loopback_base"`
	ThreadsCreate       *bool              `json:"threads_create_available,omitempty"`
}

type ToolStatus struct {
	Name    string  `json:"name"`
	Found   bool    `json:"found"`
	Version *string `json:"version"`
}

type UserCounter interface {
	Count(context.Context) (int64, error)
}
type SettingsReader interface {
	Get(context.Context, string) (any, error)
}
type Authenticator interface {
	Authenticate(context.Context, string) (auth.Context, error)
}
type Providers interface {
	Names() []string
	SupportsModel(string) bool
	ProgramFor(string) (string, bool)
}

type Dependencies struct {
	Users                UserCounter
	Settings             SettingsReader
	Authenticator        Authenticator
	Providers            Providers
	Probes               *ProbeCache
	Version              string
	AltLoopbackBase      func() *string
	InstalledUIHost      bool
	InstalledUIHostCheck func() bool
	ThreadsUIAvailable   func(context.Context) bool
	ThreadsCreate        func() bool
}

type Service struct{ dependencies Dependencies }

func New(dependencies Dependencies) *Service { return &Service{dependencies: dependencies} }

func (s *Service) Meta(ctx context.Context, headers http.Header) (Response, error) {
	count, err := s.dependencies.Users.Count(ctx)
	if err != nil {
		return Response{}, err
	}
	response := Response{Version: s.dependencies.Version, APIVersion: APIVersion, NeedsOnboarding: count == 0, Tools: make([]ToolStatus, 0), Providers: make([]string, 0), ModelFlags: make(map[string]bool)}
	if !response.NeedsOnboarding {
		if !s.callerAuthenticated(ctx, headers) {
			return response, nil
		}
		if available := s.dependencies.ThreadsCreate; available != nil {
			mounted := available()
			response.ThreadsCreate = &mounted
		}
	}
	listener, err := s.dependencies.Settings.Get(ctx, "network_listener")
	if err != nil {
		return Response{}, err
	}
	if object, ok := listener.(map[string]any); ok {
		response.NetworkListener, _ = object["enabled"].(bool)
	}
	response.Providers = append(response.Providers, s.dependencies.Providers.Names()...)
	for _, name := range response.Providers {
		response.ModelFlags[name] = s.dependencies.Providers.SupportsModel(name)
	}
	value, err := s.dependencies.Settings.Get(ctx, "default_provider")
	if err != nil {
		return Response{}, err
	}
	if name, ok := value.(string); ok && name != "" {
		for _, enabled := range response.Providers {
			if enabled == name {
				response.DefaultProvider = &name
				break
			}
		}
	}
	specs := make(map[string]string, len(detectedTools)+len(response.Providers))
	for _, name := range detectedTools {
		specs[name] = name
	}
	for _, name := range response.Providers {
		if program, ok := s.dependencies.Providers.ProgramFor(name); ok {
			if strings.Contains(program, "{cwd}") || strings.Contains(program, "{sid}") {
				delete(specs, name)
			} else {
				specs[name] = program
			}
		}
	}
	response.Tools, err = s.dependencies.Probes.Get(ctx, specs)
	if err != nil {
		return Response{}, err
	}
	if s.dependencies.AltLoopbackBase != nil {
		if base := s.dependencies.AltLoopbackBase(); base != nil {
			value := *base
			response.AltLoopbackBase = &value
		}
	}
	response.FirstPartyProfile, response.DesktopDefaultRoute = s.projectFirstParty(ctx, response.NeedsOnboarding)
	return response, nil
}

func (s *Service) callerAuthenticated(ctx context.Context, headers http.Header) bool {
	header := headers.Get("Authorization")
	if !strings.HasPrefix(header, "Bearer ") {
		return false
	}
	token := strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
	if token == "" {
		return false
	}
	credential, err := s.dependencies.Authenticator.Authenticate(ctx, token)
	return err == nil && !credential.IsScoped() && !credential.MCPOnly
}

type HealthResponse struct {
	OK bool `json:"ok"`
}

func Health() HealthResponse { return HealthResponse{OK: true} }

type ToolDetector interface {
	Detect(context.Context, string, string) ToolStatus
}

// ProbeCache single-flights the entire sorted spec map. Its completion-time TTL
// and deep copies match the source's process-wide async mutex cache. A daemon
// should share one instance across all metadata requests.
type ProbeCache struct {
	gate     chan struct{}
	detector ToolDetector
	now      func() time.Time
	valid    bool
	at       time.Time
	specs    map[string]string
	tools    []ToolStatus
}

func NewProbeCache(detector ToolDetector, now func() time.Time) *ProbeCache {
	if now == nil {
		now = time.Now
	}
	return &ProbeCache{gate: make(chan struct{}, 1), detector: detector, now: now}
}

func (c *ProbeCache) Get(ctx context.Context, specs map[string]string) ([]ToolStatus, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case c.gate <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-c.gate }()
	if c.valid && c.now().Sub(c.at) < 60*time.Second && sameSpecs(c.specs, specs) {
		return cloneTools(c.tools), nil
	}
	names := make([]string, 0, len(specs))
	for name := range specs {
		names = append(names, name)
	}
	sort.Strings(names)
	tools := make([]ToolStatus, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Add(1)
		go func(i int, name string) { defer wg.Done(); tools[i] = c.detector.Detect(ctx, name, specs[name]) }(i, name)
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.valid = true
	c.at = c.now()
	c.specs = make(map[string]string, len(specs))
	for name, program := range specs {
		c.specs[name] = program
	}
	c.tools = cloneTools(tools)
	return cloneTools(tools), nil
}

func sameSpecs(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for name, program := range a {
		if other, ok := b[name]; !ok || other != program {
			return false
		}
	}
	return true
}
func cloneTools(tools []ToolStatus) []ToolStatus {
	clone := make([]ToolStatus, len(tools))
	for i, tool := range tools {
		clone[i] = tool
		if tool.Version != nil {
			version := *tool.Version
			clone[i].Version = &version
		}
	}
	return clone
}
