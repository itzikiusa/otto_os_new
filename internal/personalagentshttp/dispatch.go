package personalagentshttp

import (
	"encoding/json"
	"net/http"
	"otto/internal/auth"
	"otto/internal/orderedjson"
	"strconv"
)

func object(values ...any) *orderedjson.Object {
	o := orderedjson.New()
	for i := 0; i < len(values); i += 2 {
		o.Set(values[i].(string), values[i+1])
	}
	return o
}
func okObject() *orderedjson.Object                    { return object("ok", true) }
func itoa(n int) string                                { return strconv.Itoa(n) }
func parseUintRaw(raw json.RawMessage) (uint64, error) { return strconv.ParseUint(string(raw), 10, 64) }
func (h *Handler) dispatch(w http.ResponseWriter, r *http.Request, a auth.Context, op string, p map[string]string) {
	var v any
	var e error
	var written bool
	switch op {
	case "list", "create", "get", "update", "remove":
		v, e, written = h.agentRoute(w, r, a, op, p)
	case "list-schedules", "create-schedule", "update-schedule", "delete-schedule":
		v, e, written = h.scheduleRoute(w, r, a, op, p)
	case "routines":
		v, e, written = h.routinesRoute(w, r, a, p)
	case "set-personality":
		v, e, written = h.personalityRoute(w, r, a, p)
	case "read-memory", "save-memory", "read-context", "save-context":
		v, e, written = h.documentRoute(w, r, a, op, p)
	case "run", "runs", "cancel", "report", "chat":
		v, e, written = h.runRoute(w, r, a, op, p)
	case "rooms", "create-room", "room", "update-room", "delete-room", "add-member", "remove-member", "messages", "post-message":
		v, e, written = h.roomRoute(w, r, a, op, p)
	case "autonomy", "save-autonomy", "goal-run", "activity", "memories", "edit-memory", "reset":
		v, e, written = h.autonomyRoute(w, r, a, op, p)
	default:
		panic("invalid compiled personal agent route")
	}
	if written {
		return
	}
	if e != nil {
		problem(w, e)
		return
	}
	respond(w, 200, v)
}
