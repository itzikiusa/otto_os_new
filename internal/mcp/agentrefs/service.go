package agentrefs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/mcp/caller"
	"otto/internal/mcp/outward"
	"otto/internal/mcp/selfcall"
	"otto/internal/orderedjson"
	"otto/internal/rustutf8"
	"otto/internal/sessionmodel"
	"sort"
	"strings"
	"sync"
	"time"
)

const LookupTimeout = 20 * time.Second

type SessionReader interface {
	Get(context.Context, string) (sessionmodel.Session, error)
}
type Options struct {
	Cache    *selfcall.Cache
	Client   *http.Client
	BaseURL  string
	Sessions SessionReader
}
type Service struct{ options Options }

func NewService(options Options) (*Service, error) {
	if options.Cache == nil || options.Client == nil || options.BaseURL == "" || options.Sessions == nil {
		return nil, errors.New("references require actual cache, host HTTP client, base URL and session reader")
	}
	return &Service{options: options}, nil
}
func pinOf(authContext auth.Context) *string {
	if authContext.MCPScope == nil || authContext.MCPScope.WorkspaceID == nil || *authContext.MCPScope.WorkspaceID == "" {
		return nil
	}
	return ptr(*authContext.MCPScope.WorkspaceID)
}

type SelfCaller struct {
	service *Service
	lease   *selfcall.Lease
	pin     *string
	ctx     context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	closed  bool
	active  sync.WaitGroup
	once    sync.Once
}

func (s *Service) Open(ctx context.Context, authContext auth.Context) (*SelfCaller, error) {
	lease, err := s.options.Cache.Lease(ctx, s.options.BaseURL, authContext.EffectiveUser.ID, selfcall.LabelRefs, caller.SelfCallBinding(authContext))
	if err != nil {
		return nil, err
	}
	owned, cancel := context.WithCancel(ctx)
	return &SelfCaller{service: s, lease: lease, pin: pinOf(authContext), ctx: owned, cancel: cancel}, nil
}
func (c *SelfCaller) Close() {
	if c == nil {
		return
	}
	c.once.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.cancel()
		c.mu.Unlock()
		c.active.Wait()
		c.lease.Release()
	})
}
func (c *SelfCaller) Get(ctx context.Context, path string) (any, error) {
	return c.getBudget(ctx, path, LookupTimeout)
}
func (c *SelfCaller) getBudget(ctx context.Context, path string, budget time.Duration) (any, error) {
	if ctx == nil {
		return nil, errors.New("reference GET requires context")
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, core.Error{Kind: core.Conflict, Detail: "reference caller is closed"}
	}
	c.active.Add(1)
	c.mu.Unlock()
	defer c.active.Done()
	requestContext, cancel := context.WithTimeout(ctx, budget)
	stopCaller := context.AfterFunc(c.ctx, cancel)
	stopDaemon := context.AfterFunc(c.service.options.Cache.Lifetime(), cancel)
	defer func() { stopCaller(); stopDaemon(); cancel() }()
	if c.ctx.Err() != nil || c.service.options.Cache.Lifetime().Err() != nil {
		cancel()
	}
	request, err := http.NewRequestWithContext(requestContext, http.MethodGet, strings.TrimRight(c.service.options.BaseURL, "/")+path, nil)
	if err != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: "self-call: " + err.Error()}
	}
	request.Header.Set("Authorization", "Bearer "+c.lease.Token())
	request.Header.Set("X-Otto-Agent", "mcp-outward")
	response, err := c.service.options.Client.Do(request)
	if err != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: "self-call: " + err.Error()}
	}
	defer response.Body.Close()
	// This source reference path deliberately differs from outward parse_self:
	// failed body reads use empty text even for2xx. Do not invent stricter policy.
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		raw = nil
	}
	text := rustutf8.Lossy(raw)
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, StatusError(response.StatusCode, text)
	}
	return outward.ParseSelfOK(text), nil
}
func ReadableWorkspaces(ctx context.Context, requester *SelfCaller, pin *string) ([]Listing, error) {
	value, err := requester.Get(ctx, "/api/v1/workspaces")
	if err != nil {
		return nil, err
	}
	rows, _ := value.([]any)
	out := []Listing{}
	for _, row := range rows {
		if archived, ok := field(row, "archived").(bool); ok && archived {
			continue
		}
		id, ok := field(row, "id").(string)
		if !ok {
			continue
		}
		name, ok := field(row, "name").(string)
		if !ok {
			name = id
		}
		if pin == nil || *pin == id {
			out = append(out, Listing{ID: id, Name: name})
		}
	}
	return out, nil
}
func LoadCandidates(ctx context.Context, requester *SelfCaller, kind Kind, pin, filter, prefer *string) ([]Candidate, error) {
	out := []Candidate{}
	if kind.Scope == Global {
		value, err := requester.Get(ctx, kind.List)
		if err != nil {
			return nil, err
		}
		out = CandidatesFrom(kind, value, nil)
		if kind.Key == "workspace" {
			kept := []Candidate{}
			for _, candidate := range out {
				archived, _ := field(candidate.Row, "archived").(bool)
				if !archived && (pin == nil || *pin == candidate.ID) {
					kept = append(kept, candidate)
				}
			}
			out = kept
		}
	} else {
		workspaces, err := ReadableWorkspaces(ctx, requester, pin)
		if err != nil {
			return nil, err
		}
		if filter != nil {
			kept := []Listing{}
			for _, workspace := range workspaces {
				if workspace.ID == *filter {
					kept = append(kept, workspace)
				}
			}
			workspaces = kept
			if len(workspaces) == 0 {
				suffix := ""
				if pin != nil {
					suffix = " (this token is scoped to workspace '" + *pin + "')"
				}
				return nil, core.Error{Kind: core.Forbidden, Detail: fmt.Sprintf("workspace '%s' is not one you can read%s", *filter, suffix)}
			}
		}
		sort.SliceStable(workspaces, func(i, j int) bool {
			a, b := workspaces[i], workspaces[j]
			ac, bc := prefer != nil && a.ID == *prefer, prefer != nil && b.ID == *prefer
			if ac != bc {
				return ac
			}
			return sourceLower(a.Name) < sourceLower(b.Name)
		})
		var firstError error
		anyOK := false
		for _, workspace := range workspaces {
			path := strings.ReplaceAll(kind.List, "{ws}", outward.Segment(workspace.ID))
			value, err := requester.Get(ctx, path)
			if err != nil {
				if firstError == nil {
					firstError = err
				}
				continue
			}
			anyOK = true
			var listing *Listing
			if kind.Scope == Workspace {
				owned := workspace
				listing = &owned
			}
			out = append(out, CandidatesFrom(kind, value, listing)...)
			if kind.Scope == Library {
				break
			}
		}
		if !anyOK && firstError != nil {
			return nil, firstError
		}
	}
	seen := map[string]bool{}
	dedup := []Candidate{}
	for _, candidate := range out {
		if !seen[candidate.ID] {
			seen[candidate.ID] = true
			dedup = append(dedup, candidate)
		}
	}
	return dedup, nil
}
func (s *Service) Resolve(ctx context.Context, authContext auth.Context, kind Kind, arg string, reference, filter, prefer *string) (Candidate, MatchedBy, error) {
	requester, err := s.Open(ctx, authContext)
	if err != nil {
		return Candidate{}, MatchedBy{}, err
	}
	defer requester.Close()
	return s.ResolveWith(ctx, requester, kind, arg, reference, filter, prefer)
}
func (s *Service) ResolveWith(ctx context.Context, requester *SelfCaller, kind Kind, arg string, reference, filter, prefer *string) (Candidate, MatchedBy, error) {
	if requester == nil || requester.service != s {
		return Candidate{}, MatchedBy{}, errors.New("references caller belongs to a different service")
	}
	pin := requester.pin
	if pin != nil && filter != nil && *pin != *filter {
		return Candidate{}, MatchedBy{}, core.Error{Kind: core.Forbidden, Detail: "this token is scoped to workspace '" + *pin + "'"}
	}
	candidates, err := LoadCandidates(ctx, requester, kind, pin, filter, prefer)
	if err != nil {
		return Candidate{}, MatchedBy{}, err
	}
	ref := ""
	if reference != nil {
		ref = strings.TrimSpace(*reference)
	}
	if ref != "" {
		preferred := prefer
		if preferred == nil {
			preferred = filter
		}
		match := MatchRef(kind, candidates, ref, preferred)
		switch match.Kind {
		case One:
			candidate := match.Candidate
			candidate.Row = orderedjson.Clone(candidate.Row)
			return candidate, match.By, nil
		case Ambiguous:
			return Candidate{}, MatchedBy{}, AmbiguousError(kind, arg, ref, match.Hits)
		default:
			return Candidate{}, MatchedBy{}, NotFoundError(kind, arg, ref, candidates)
		}
	}
	if kind.SoleDefault && len(candidates) == 1 {
		return candidates[0], MatchedBy{Kind: BySole}, nil
	}
	return Candidate{}, MatchedBy{}, NotFoundError(kind, arg, "", candidates)
}
func (s *Service) CallerSessionWorkspace(ctx context.Context, authContext auth.Context) *string {
	id := caller.CallingSession(authContext)
	if id == nil {
		return nil
	}
	session, err := s.options.Sessions.Get(ctx, *id)
	if err != nil {
		return nil
	}
	return ptr(session.WorkspaceID)
}
func (s *Service) Directory(ctx context.Context, authContext auth.Context, kind Kind, filter, current *string) (any, error) {
	requester, err := s.Open(ctx, authContext)
	if err != nil {
		return nil, err
	}
	defer requester.Close()
	candidates, err := LoadCandidates(ctx, requester, kind, requester.pin, filter, current)
	requester.Close()
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	items := []any{}
	for _, candidate := range candidates {
		if candidate.WorkspaceID != nil {
			seen[*candidate.WorkspaceID] = true
		}
		items = append(items, candidate.JSON(kind, current))
	}
	value := orderedjson.New()
	value.Set("kind", kind.Key)
	value.Set("items", items)
	value.Set("current_workspace_id", optionString(current))
	value.Set("workspace_count", len(seen))
	return value, nil
}
func RejectRestricted(authContext auth.Context) error {
	if authContext.IsScoped() || authContext.MCPOnly {
		return core.Error{Kind: core.Forbidden, Detail: "discovery is not available to share-link or MCP-restricted tokens"}
	}
	return nil
}
func UnknownKindError(key string) error {
	names := []string{}
	for _, kind := range sourceKinds {
		names = append(names, kind.Key)
	}
	return core.Error{Kind: core.Invalid, Detail: "unknown kind '" + key + "' — one of: " + strings.Join(names, ", ")}
}
