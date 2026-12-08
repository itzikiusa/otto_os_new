package personalagentshttp

import (
	"fmt"
	"net/http"
	"otto/internal/auth"
	"otto/internal/personalagentsrepo"
	"otto/internal/serdejson"
	"strings"
)

var personalitySchema = serdejson.Schema{
	Name: "SetPersonalityReq",
	Fields: []serdejson.Field{
		opt("preset", serdejson.String, true),
		opt("note", serdejson.String, true),
	},
}

var validPersonalityPresets = map[string]bool{
	"chief":       true,
	"warm":        true,
	"blunt":       true,
	"nerdy":       true,
	"cynical":     true,
	"strict":      true,
	"independent": true,
	"autodidact":  true,
	"playful":     true,
	"formal":      true,
	"terse":       true,
}

func (h *Handler) personalityRoute(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) (any, error, bool) {
	ctx := r.Context()
	m, ok := decode(w, r, personalitySchema)
	if !ok {
		return nil, nil, true
	}
	agent, e := h.load(ctx, a, p["id"], auth.Editor)
	if e != nil {
		return nil, e, false
	}
	preset := httpString(m, "preset")
	note := httpString(m, "note")
	if note != nil {
		if e = h.requireOwner(ctx, a, agent, []string{"personality note"}); e != nil {
			return nil, e, false
		}
		if len(*note) > 1024 {
			return nil, invalid("the personality note is over 1 KB"), false
		}
	}
	if preset != nil {
		trimmed := strings.TrimSpace(*preset)
		if trimmed != "" && !validPersonalityPresets[trimmed] {
			return nil, invalid(fmt.Sprintf("unknown personality '%s'", trimmed)), false
		}
	}
	current, e := h.o.Agents.Autonomy(ctx, agent.ID)
	if e != nil {
		return nil, e, false
	}
	next := current
	var pers personalagentsrepo.AgentPersonality
	if current.Personality != nil {
		pers = *current.Personality
	}
	if preset != nil {
		pers.Preset = strings.TrimSpace(*preset)
	}
	if note != nil {
		pers.Note = strings.TrimSpace(*note)
	}
	next.Personality = &pers
	if e = h.o.Agents.SaveAutonomy(ctx, agent.ID, next); e != nil {
		return nil, e, false
	}
	h.o.AgentPolicy.InvalidateAutonomy(agent.ID)
	return object("personality", pers), nil, false
}
