package personalagentshttp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"otto/internal/agentpolicy"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/personalagentsrepo"
	"otto/internal/serdejson"
)

const MaxRoomPostBytes = 16 * 1024
const MaxRoomNameChars = 120
const MaxGoals = 20
const MaxRules = 30
const MaxTextChars = 500

func invalid(s string) error   { return core.Error{Kind: core.Invalid, Detail: s} }
func forbidden(s string) error { return core.Error{Kind: core.Forbidden, Detail: s} }
func checkProvider(s string) error {
	p := strings.TrimSpace(s)
	for _, c := range p {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return invalid(fmt.Sprintf("provider '%s' is not a valid provider name", p))
		}
	}
	return nil
}
func checkTimezone(s string) error {
	v := strings.TrimSpace(s)
	if v == "" {
		return nil
	}
	if v != "Local" && !strings.HasPrefix(v, "/") {
		if _, e := time.LoadLocation(v); e == nil {
			return nil
		}
	}
	return invalid(fmt.Sprintf("unknown timezone '%s'", s))
}
func jsonValue(raw json.RawMessage) any {
	normal, e := serdejson.ParseValue(raw)
	if e != nil {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(normal))
	d.UseNumber()
	var v any
	_ = d.Decode(&v)
	return v
}

// serde_json::Value compares numbers by their materialized variant/value,
// not their original decimal spelling. Integer and float variants stay distinct.
func jsonEqual(a, b json.RawMessage) bool {
	return reflect.DeepEqual(comparableJSON(jsonValue(a)), comparableJSON(jsonValue(b)))
}
func comparableJSON(v any) any {
	switch x := v.(type) {
	case json.Number:
		n, e := serdejson.NormalizeNumber(string(x))
		if e != nil {
			return x
		}
		if strings.ContainsAny(string(n), ".eE") {
			// The shared source parser already chose the f64 bits and emitted
			// their shortest decimal. Recover those bits without reparsing the
			// original spelling through a different decimal algorithm.
			f, _ := strconv.ParseFloat(string(n), 64)
			return f
		}
		return n
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, value := range x {
			out[k] = comparableJSON(value)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, value := range x {
			out[i] = comparableJSON(value)
		}
		return out
	default:
		return v
	}
}
func checkDelivery(raw json.RawMessage) error {
	kind := "none"
	if m, ok := jsonValue(raw).(map[string]any); ok {
		if s, ok := m["type"].(string); ok {
			kind = s
		}
	}
	switch kind {
	case "none", "slack", "telegram", "email", "webhook":
		return nil
	}
	return invalid(fmt.Sprintf("delivery type must be none|slack|telegram|email|webhook (got '%s')", kind))
}
func roomName(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", invalid("name is required")
	}
	if utf8.RuneCountInString(s) > MaxRoomNameChars {
		return "", invalid(fmt.Sprintf("room name is longer than %d characters", MaxRoomNameChars))
	}
	return s, nil
}

type updateAgentReq struct {
	Name, Avatar, SoulMD, Provider, Model, CWD *string
	Browser                                    *bool
	Delivery                                   *json.RawMessage
	Enabled                                    *bool
}

func ownerOnlyChanges(a personalagentsrepo.PersonalAgent, r updateAgentReq) []string {
	out := []string{}
	for _, p := range []struct {
		value     *string
		old, name string
	}{{r.SoulMD, a.SoulMD, "instructions"}, {r.Provider, a.Provider, "provider"}, {r.Model, a.Model, "model"}, {r.CWD, a.CWD, "folder"}} {
		if p.value != nil && *p.value != p.old {
			out = append(out, p.name)
		}
	}
	if r.Browser != nil && *r.Browser != a.Browser {
		out = append(out, "browser access")
	}
	if r.Delivery != nil && !jsonEqual(*r.Delivery, a.Delivery) {
		out = append(out, "delivery")
	}
	return out
}
func boundRoomSession(a auth.Context, requested *string) (*string, error) {
	if requested != nil && *requested == "" {
		requested = nil
	}
	own := a.ManagedSessionID
	if own == nil {
		own = a.MCPSessionID
	}
	if own != nil {
		if requested != nil && *requested != *own {
			return nil, forbidden("an agent session can only read or post in rooms as itself")
		}
		s := *own
		return &s, nil
	}
	if requested == nil {
		return nil, nil
	}
	s := *requested
	return &s, nil
}

type goalIn struct {
	ID      *string
	Text    string
	Enabled *bool
}
type ruleIn struct {
	ID   *string
	Text string
}
type saveAutonomyReq struct {
	Proactive *personalagentsrepo.ProactiveConfig
	Goals     *[]goalIn
	Rules     *[]ruleIn
	Primary   *bool
}

func cleanText(raw, what string) (string, error) {
	s := strings.TrimSpace(raw)
	if utf8.RuneCountInString(s) > MaxTextChars {
		return "", invalid(fmt.Sprintf("%s is longer than %d characters", what, MaxTextChars))
	}
	return s, nil
}
func inputID(id *string) string {
	if id != nil && strings.TrimSpace(*id) != "" {
		return *id
	}
	return core.NewID()
}
func mergeAutonomy(old personalagentsrepo.AgentAutonomy, r saveAutonomyReq) (personalagentsrepo.AgentAutonomy, error) {
	next := old
	next.Goals = append([]personalagentsrepo.StandingGoal{}, old.Goals...)
	next.Rules = append([]personalagentsrepo.AgentRule{}, old.Rules...)
	if r.Proactive != nil {
		next.Proactive = *r.Proactive
		next.Proactive.RunsPerDay = max(1, min(24, next.Proactive.RunsPerDay))
		next.Proactive.MaxMinutes = max(1, min(60, next.Proactive.MaxMinutes))
	}
	if r.Goals != nil {
		if len(*r.Goals) > MaxGoals {
			return next, invalid(fmt.Sprintf("at most %d standing goals", MaxGoals))
		}
		next.Goals = []personalagentsrepo.StandingGoal{}
		for _, g := range *r.Goals {
			s, e := cleanText(g.Text, "a goal")
			if e != nil {
				return next, e
			}
			if s == "" {
				continue
			}
			id := inputID(g.ID)
			var last *string
			for _, prev := range old.Goals {
				if prev.ID == id {
					last = prev.LastRunAt
					break
				}
			}
			enabled := g.Enabled == nil || *g.Enabled
			next.Goals = append(next.Goals, personalagentsrepo.StandingGoal{ID: id, Text: s, Enabled: enabled, LastRunAt: last})
		}
	}
	if r.Rules != nil {
		if len(*r.Rules) > MaxRules {
			return next, invalid(fmt.Sprintf("at most %d rules", MaxRules))
		}
		next.Rules = []personalagentsrepo.AgentRule{}
		for _, rule := range *r.Rules {
			s, e := cleanText(rule.Text, "a rule")
			if e != nil {
				return next, e
			}
			if s == "" {
				continue
			}
			var enforce *personalagentsrepo.RuleEnforcement
			if v := agentpolicy.DeriveEnforcement(s); v != nil {
				enforce = &personalagentsrepo.RuleEnforcement{Kind: v.Kind, Terms: append([]string{}, v.Terms...)}
			}
			next.Rules = append(next.Rules, personalagentsrepo.AgentRule{ID: inputID(rule.ID), Text: s, Enforce: enforce})
		}
	}
	if r.Primary != nil {
		next.Primary = *r.Primary
	}
	return next, nil
}
func ownerAutonomyChanges(a, b personalagentsrepo.AgentAutonomy) []string {
	texts := func(c personalagentsrepo.AgentAutonomy, goals bool) []string {
		out := []string{}
		if goals {
			for _, g := range c.Goals {
				out = append(out, g.Text)
			}
		} else {
			for _, r := range c.Rules {
				out = append(out, r.Text)
			}
		}
		sort.Strings(out)
		return out
	}
	out := []string{}
	if !reflect.DeepEqual(texts(a, true), texts(b, true)) {
		out = append(out, "standing goals")
	}
	if !reflect.DeepEqual(texts(a, false), texts(b, false)) {
		out = append(out, "rules")
	}
	return out
}

// Process-wide per-agent chat lock, matching source KeyedLocks. Unused keys
// are retired, and cancellation never leaks a waiter reference.
type lockEntry struct {
	token chan struct{}
	refs  int
}
type keyLocks struct {
	mu      sync.Mutex
	entries map[string]*lockEntry
}

var chatLocks = keyLocks{entries: map[string]*lockEntry{}}

func (k *keyLocks) entry(id string) *lockEntry {
	k.mu.Lock()
	defer k.mu.Unlock()
	e := k.entries[id]
	if e == nil {
		e = &lockEntry{token: make(chan struct{}, 1)}
		e.token <- struct{}{}
		k.entries[id] = e
	}
	e.refs++
	return e
}
func (k *keyLocks) drop(id string, e *lockEntry) {
	k.mu.Lock()
	defer k.mu.Unlock()
	e.refs--
	if e.refs == 0 {
		delete(k.entries, id)
	}
}
func (k *keyLocks) release(id string, e *lockEntry) func() {
	var once sync.Once
	return func() { once.Do(func() { e.token <- struct{}{}; k.drop(id, e) }) }
}
func (k *keyLocks) lock(ctx context.Context, id string) (func(), error) {
	e := k.entry(id)
	select {
	case <-e.token:
		return k.release(id, e), nil
	case <-ctx.Done():
		k.drop(id, e)
		return nil, ctx.Err()
	}
}
func (k *keyLocks) tryLock(id string) func() {
	e := k.entry(id)
	select {
	case <-e.token:
		return k.release(id, e)
	default:
		k.drop(id, e)
		return nil
	}
}
