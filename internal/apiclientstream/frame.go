package apiclientstream

import (
	"errors"
	ws "github.com/gorilla/websocket"
	"otto/internal/orderedjson"
)

// The source sends Value::to_string text: insertion order, no HTML escaping and
// no Encoder newline. These shapes are an internal closed source catalog.
func sourceFrameBytes(value any) ([]byte, error) {
	o := orderedjson.New()
	if e, ok := value.(*event); ok {
		o.Set("type", e.Type)
		o.Set("event", e.Event)
		o.Set("data", e.Data)
		o.Set("id", e.ID)
		return orderedjson.Marshal(o)
	}
	m, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("invalid API stream frame")
	}
	kind, _ := m["type"].(string)
	keys := []string{"type"}
	switch kind {
	case "open", "closed":
		keys = append(keys, "detail")
	case "error":
		keys = append(keys, "message")
	case "message":
		keys = append(keys, "dir", "data", "binary")
	default:
		return nil, errors.New("unknown API stream frame")
	}
	for _, key := range keys {
		v, ok := m[key]
		if !ok {
			return nil, errors.New("incomplete API stream frame")
		}
		o.Set(key, v)
	}
	return orderedjson.Marshal(o)
}
func writeFrame(c *ws.Conn, value any) error {
	raw, err := sourceFrameBytes(value)
	if err != nil {
		return err
	}
	return c.WriteMessage(ws.TextMessage, raw)
}
