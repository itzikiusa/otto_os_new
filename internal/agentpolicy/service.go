package agentpolicy

import (
	"context"
	"database/sql"
	"errors"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/mcp/valuejson"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"sync"
)

type Options struct {
	Store  *state.Store
	Events *events.Bus
	BootID string
}
type Binding struct {
	ReadOnly    bool
	AgentID     *string
	WorkspaceID string
	Unattended  bool
}
type CallingAgent struct{ AgentID, WorkspaceID, SessionID string }
type Service struct {
	options    Options
	sessions   *sessionsrepo.Repo
	activity   *Activity
	mu         sync.Mutex
	bindings   map[string]Binding
	autonomy   map[string][]Rule
	generation uint64
}

func New(options Options) (*Service, error) {
	if options.Store == nil || options.Events == nil || options.BootID == "" {
		return nil, errors.New("agent policy requires actual state, event bus and daemon boot identity")
	}
	return &Service{options: options, sessions: sessionsrepo.New(options.Store), activity: newActivity(options.Events, options.BootID), bindings: map[string]Binding{}, autonomy: map[string][]Rule{}}, nil
}
func (s *Service) Activity() *Activity { return s.activity }
func cloneString(value *string) *string {
	if value == nil {
		return nil
	}
	out := *value
	return &out
}
func cloneBinding(value Binding) Binding { value.AgentID = cloneString(value.AgentID); return value }
func bindingOf(session sessionmodel.Session) *Binding {
	meta, err := valuejson.Decode(session.Meta)
	if err != nil {
		return nil
	}
	object, _ := meta.(map[string]any)
	var agent *string
	if value, ok := object["personal_agent"].(string); ok {
		agent = &value
	}
	return &Binding{ReadOnly: MetaIsReadOnly(meta), AgentID: agent, WorkspaceID: session.WorkspaceID, Unattended: UnattendedAutomation(meta)}
}

// Only successful typed session reads are cached. These creation metadata
// fields are immutable in source; missing/corrupt rows are retried, not cached.
func (s *Service) SessionBinding(ctx context.Context, id string) *Binding {
	s.mu.Lock()
	binding, ok := s.bindings[id]
	s.mu.Unlock()
	if ok {
		copy := cloneBinding(binding)
		return &copy
	}
	row, err := s.sessions.Get(ctx, id)
	if err != nil {
		return nil
	}
	parsed := bindingOf(row)
	if parsed == nil {
		return nil
	}
	s.mu.Lock()
	if len(s.bindings) >= 512 {
		if _, present := s.bindings[id]; !present {
			clear(s.bindings)
		}
	}
	s.bindings[id] = cloneBinding(*parsed)
	s.mu.Unlock()
	return parsed
}
func (s *Service) SessionReadOnly(ctx context.Context, id string) *bool {
	binding := s.SessionBinding(ctx, id)
	if binding == nil {
		return nil
	}
	value := binding.ReadOnly
	return &value
}

// InvalidateAutonomy is called after the actual source autonomy save/delete.
// Generation prevents an older overlapping row read from repopulating cache.
func (s *Service) InvalidateAutonomy(id string) {
	s.mu.Lock()
	s.generation++
	delete(s.autonomy, id)
	s.mu.Unlock()
}
func cloneRules(rules []Rule) []Rule {
	out := make([]Rule, len(rules))
	copy(out, rules)
	for i, rule := range out {
		if rule.Enforce != nil {
			copy := *rule.Enforce
			copy.Terms = append([]string{}, rule.Enforce.Terms...)
			out[i].Enforce = &copy
		}
	}
	return out
}
func (s *Service) rules(ctx context.Context, id string) []Rule {
	s.mu.Lock()
	rules, ok := s.autonomy[id]
	generation := s.generation
	s.mu.Unlock()
	if ok {
		return cloneRules(rules)
	}
	var raw string
	err := s.options.Store.Reader.QueryRowContext(ctx, `SELECT config_json FROM personal_agent_autonomy WHERE agent_id=?`, id).Scan(&raw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return []Rule{}
	}
	rules = []Rule{}
	if err == nil {
		rules = parseAutonomyRules([]byte(raw))
	}
	s.mu.Lock()
	if s.generation == generation {
		if len(s.autonomy) >= 512 {
			if _, present := s.autonomy[id]; !present {
				clear(s.autonomy)
			}
		}
		s.autonomy[id] = cloneRules(rules)
	}
	s.mu.Unlock()
	return rules
}
func (s *Service) Evaluate(ctx context.Context, credential auth.Context, bare string, args any, preloaded *sessionmodel.Session) (Gate, *CallingAgent) {
	// This source helper prefers MCP binding; ui_bridge::calling_session has a
	// distinct managed-first rule and must not silently be substituted here.
	sid := credential.MCPSessionID
	if sid == nil {
		sid = credential.ManagedSessionID
	}
	if sid == nil {
		return Decide(false, nil, bare, args), nil
	}
	var binding *Binding
	if preloaded != nil && preloaded.ID == *sid {
		binding = bindingOf(*preloaded)
	} else {
		binding = s.SessionBinding(ctx, *sid)
	}
	if binding == nil {
		if ReadOnlyDenies(bare) {
			return Gate{Kind: Deny, Reason: "the calling session could not be resolved — refusing a mutating call"}, nil
		}
		return Decide(false, nil, bare, args), nil
	}
	var agent *CallingAgent
	rules := []Rule{}
	if binding.AgentID != nil {
		agent = &CallingAgent{AgentID: *binding.AgentID, WorkspaceID: binding.WorkspaceID, SessionID: *sid}
		rules = s.rules(ctx, agent.AgentID)
	}
	gate := Decide(binding.ReadOnly, rules, bare, args)
	if agent == nil && binding.Unattended && gate.Kind == ForceApproval && gate.Risk == "sensitive" {
		gate = Gate{Kind: Pass}
	}
	if agent != nil {
		s.activity.RecordToolCall(agent.WorkspaceID, agent.AgentID, agent.SessionID, bare, gate)
	}
	return gate, agent
}
