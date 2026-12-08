package workflows

import (
	"encoding/json"
	"fmt"
	"net/url"
	"otto/internal/cadence"
	"otto/internal/orderedjson"
	"strings"
	"time"
)

var FireableEventKinds = []string{"review_changed", "budget_exceeded", "product_changed", "swarm_status", "improvement_run_finished", "insight_ready"}

// ValidateTriggerSpec is the source write-time guard; it never starts a consumer.
func ValidateTriggerSpec(kind string, raw json.RawMessage) error {
	if kind != "schedule" && kind != "event" && kind != "webhook" && kind != "chat" {
		return invalid("unsupported trigger kind")
	}
	m := bindingFields(raw)
	if z, ok := stringSpec(m, "timezone"); ok {
		if _, e := time.LoadLocation(z); e != nil || z == "Local" || z == "" {
			return invalid(fmt.Sprintf("Unknown IANA timezone '%s'", z))
		}
	}
	if c, ok := stringSpec(m, "result_channel"); ok && c != "" {
		chat, _ := stringSpec(m, "result_chat")
		if (c != "slack" && c != "telegram") || strings.TrimSpace(chat) == "" {
			return invalid("Result delivery needs slack|telegram and a chat/channel ID")
		}
	}
	if value, ok := stringSpec(m, "result_webhook"); ok && value != "" {
		u, e := url.Parse(value)
		if e != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return invalid("Result webhook must be an HTTP(S) URL")
		}
	}
	switch kind {
	case "schedule":
		return cadence.Validate(raw)
	case "event":
		ek, _ := stringSpec(m, "event_kind")
		if ek == "workflow_run_updated" {
			return invalid("event_kind 'workflow_run_updated' is not allowed: the engine emits it on every node transition, so triggering on it would recursively spawn runs")
		}
		good := false
		for _, v := range FireableEventKinds {
			good = good || ek == v
		}
		if !good {
			return invalid(fmt.Sprintf("event_kind must be one of %s (got '%s')", strings.Join(FireableEventKinds, "|"), ek))
		}
		if f, ok := m["filter_json"]; ok && string(f) != "null" {
			var obj map[string]json.RawMessage
			if json.Unmarshal(f, &obj) != nil {
				return invalid("filter_json must be a flat object of field: expected-value pairs")
			}
		}
	case "chat":
		channel, _ := stringSpec(m, "channel")
		chat, _ := stringSpec(m, "chat")
		if (channel != "slack" && channel != "telegram") || strings.TrimSpace(chat) == "" {
			return invalid("Chat binding needs slack|telegram and a chat/channel ID")
		}
	}
	return nil
}
func SanitizeInput(raw json.RawMessage, webhook bool, spec json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 {
		raw = json.RawMessage("null")
	}
	v, e := orderedjson.Decode(raw)
	if e != nil {
		return nil, e
	}
	obj, isobj := v.(*orderedjson.Object)
	if isobj {
		keys := []string{}
		obj.Range(func(k string, _ any) bool {
			reserved := strings.HasPrefix(k, "origin_") || k == "channel" || k == "chat" || k == "thread"
			if webhook {
				for _, name := range []string{"result_channel", "result_chat", "result_thread", "result_webhook", "callback_url", "working_directory", "repos", "worktree", "worktree_path", "cwd", "repo_id", "base", "pr", "pr_branch"} {
					reserved = reserved || k == name
				}
			}
			if reserved {
				keys = append(keys, k)
			}
			return true
		})
		for _, k := range keys {
			obj.Remove(k)
		}
	}
	if webhook {
		if !isobj {
			obj = orderedjson.New()
			if v != nil {
				obj.Set("payload", v)
			}
		}
		s, _ := orderedjson.Decode(spec)
		if s, ok := s.(*orderedjson.Object); ok {
			for _, k := range []string{"result_channel", "result_chat", "result_thread", "result_webhook", "working_directory", "repo_id", "base", "pr_branch"} {
				if value, ok := s.Get(k); ok {
					if value, ok := value.(string); ok && strings.TrimSpace(value) != "" {
						obj.Set(k, value)
					}
				}
			}
			if value, ok := s.Get("pr"); ok {
				switch value.(type) {
				case string, json.Number, float64:
					obj.Set("pr", value)
				}
			}
			if value, ok := s.Get("repos"); ok {
				if _, ok := value.([]any); ok {
					obj.Set("repos", value)
				}
			}
		}
		v = obj
	}
	return orderedjson.Marshal(v)
}
func SeedReviewMode(raw json.RawMessage, mode *string) (json.RawMessage, error) {
	if mode == nil {
		return raw, nil
	}
	normalized := strings.TrimSpace(*mode)
	if normalized != "fan_out" && normalized != "orchestrator" {
		return nil, invalid(`review_mode must be "fan_out" or "orchestrator"`)
	}
	if len(raw) == 0 {
		raw = json.RawMessage("null")
	}
	v, e := orderedjson.Decode(raw)
	if e != nil {
		return nil, e
	}
	obj, ok := v.(*orderedjson.Object)
	if v == nil {
		obj = orderedjson.New()
	} else if !ok {
		return nil, invalid("input must be a JSON object when review_mode is set")
	}
	obj.Set("review_mode", normalized)
	return orderedjson.Marshal(obj)
}
func ApprovalAncestors(g Graph, start string) []string {
	pred := map[string][]string{}
	for _, e := range g.Edges {
		pred[e.Target] = append(pred[e.Target], e.Source)
	}
	seen := map[string]bool{}
	todo := append([]string{}, pred[start]...)
	out := []string{}
	for len(todo) > 0 {
		n := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if n == start || seen[n] {
			continue
		}
		seen[n] = true
		for _, node := range g.Nodes {
			if node.ID == n && node.Kind == "human_approval" {
				out = append(out, n)
			}
		}
		todo = append(todo, pred[n]...)
	}
	return out
}

// HTTPHostMatches verifies borrowed stores belong to this exact service/database.
func (s *Service) HTTPHostMatches(store *Store, triggers *TriggersStore, progress *ProgressStore) bool {
	return s != nil && store != nil && triggers != nil && progress != nil && s.o.Store == store && s.o.Triggers == triggers && s.o.Progress == progress && store.db == triggers.db && store.db == progress.db
}
func (s *Service) DriverAlive(id string) bool { s.mu.Lock(); defer s.mu.Unlock(); return s.owned[id] }
