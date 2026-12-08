package assistant

import (
	"encoding/json"
	"fmt"
	"otto/internal/orderedjson"
	"slices"
	"strings"
)

type ApprovalCard struct {
	Where              string  `json:"where"`
	What               string  `json:"what"`
	WhoSees            string  `json:"who_sees"`
	Reason             string  `json:"reason"`
	Tool               *string `json:"tool"`
	Destination        *string `json:"destination"`
	Category           string  `json:"category"`
	AlwaysAllowAllowed bool    `json:"always_allow_allowed"`
}

var approvalCategories = []string{"send", "post", "publish", "purchase", "delete", "submit", "prod", "other"}

func ApprovalCardFrom(raw json.RawMessage) (ApprovalCard, error) {
	value, e := orderedjson.Decode(raw)
	if e != nil {
		return ApprovalCard{}, e
	}
	obj, _ := value.(*orderedjson.Object)
	optional := func(key string) *string {
		if obj == nil {
			return nil
		}
		v, present := obj.Get(key)
		if !present {
			return nil
		}
		text, ok := v.(string)
		if !ok {
			return nil
		}
		text = strings.TrimSpace(text)
		if text == "" {
			return nil
		}
		return stringPointer(takeChars(text, 400))
	}
	category := "other"
	if v := optional("category"); v != nil {
		category = lower(*v)
	}
	if !slices.Contains(approvalCategories, category) {
		return ApprovalCard{}, fmt.Errorf("`category` must be one of %s", strings.Join(approvalCategories, "|"))
	}
	required := func(key string) (string, error) {
		if obj != nil {
			v, _ := obj.Get(key)
			if text, ok := v.(string); ok {
				if text = strings.TrimSpace(text); text != "" {
					return takeChars(text, 4000), nil
				}
			}
		}
		return "", fmt.Errorf("`%s` is required", key)
	}
	card := ApprovalCard{Category: category, Tool: optional("tool"), Destination: optional("destination"), AlwaysAllowAllowed: category != "purchase" && category != "prod"}
	for _, entry := range []struct {
		name   string
		target *string
	}{{"where", &card.Where}, {"what", &card.What}, {"who_sees", &card.WhoSees}, {"reason", &card.Reason}} {
		text, e := required(entry.name)
		if e != nil {
			return ApprovalCard{}, e
		}
		*entry.target = text
	}
	return card, nil
}
func AlwaysAllowResource(card ApprovalCard) *string {
	if card.Tool == nil || card.Destination == nil {
		return nil
	}
	return stringPointer(*card.Tool + "|" + *card.Destination + "|" + card.Category + "|" + takeChars(lower(strings.TrimSpace(card.What)), 200))
}
func NextTaskState(kind, state string, needs *string, action string) (string, error) {
	open := state == "needs_you"
	live := state == "queued" || state == "running"
	isNeeds := func(v string) bool { return needs != nil && *needs == v }
	if (action == "takeover" || action == "handback") && kind == "delegation" {
		return "", fmt.Errorf("delegated runs cannot pause and resume; open the agent session or cancel the task")
	}
	if (action == "approve" || action == "deny") && open && !isNeeds("takeover") {
		if isNeeds("question") && (kind == "task" || kind == "delegation") {
			if action == "approve" {
				return "running", nil
			}
			return "cancelled", nil
		}
		return "done", nil
	}
	if action == "takeover" && live {
		return "needs_you", nil
	}
	if action == "handback" && open && isNeeds("takeover") {
		return "running", nil
	}
	if action == "cancel" && (live || open) {
		return "cancelled", nil
	}
	if !slices.Contains([]string{"approve", "deny", "takeover", "handback", "cancel"}, action) {
		return "", fmt.Errorf("unknown action '%s'", action)
	}
	return "", fmt.Errorf("cannot %s a task that is %s", action, state)
}
