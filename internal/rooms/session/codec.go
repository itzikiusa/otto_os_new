package session

import (
	"bytes"
	"encoding/json"
	"errors"
	"otto/internal/rooms/games"
	"otto/internal/serdejson"
	"strconv"
)

func required(name string, kind serdejson.Kind) serdejson.Field {
	return serdejson.Field{Name: name, Kind: kind, Required: true}
}
func enumeration(name string, variants ...string) serdejson.Field {
	f := required(name, serdejson.Enum)
	f.Variants = variants
	return f
}

var pointSchema = serdejson.Schema{Name: "RoomPoint", DenyUnknown: true, Fields: []serdejson.Field{required("x", serdejson.Float64), required("y", serdejson.Float64)}}

func pointArray(name string) serdejson.Field {
	element := serdejson.Field{Kind: serdejson.Struct, Schema: &pointSchema}
	return serdejson.Field{Name: name, Kind: serdejson.Array, Required: true, Element: &element}
}

var actionFields = map[string][]serdejson.Field{
	"heartbeat": {}, "recap_consent": {required("epoch", serdejson.Uint64), required("allow", serdejson.Bool)}, "recap_start": {required("epoch", serdejson.Uint64)}, "recap_pause": {}, "recap_stop": {}, "request_ice": {}, "audio_applied": {required("epoch", serdejson.Uint64)},
	"admit": {required("member_id", serdejson.String), enumeration("role", "host", "viewer", "editor")}, "reject": {required("member_id", serdejson.String)}, "role": {required("member_id", serdejson.String), enumeration("role", "host", "viewer", "editor")}, "request_control": {}, "grant_control": {required("member_id", serdejson.String)}, "release_control": {}, "chat": {required("text", serdejson.String), required("nonce", serdejson.String)}, "leave": {}, "end": {}, "remove": {required("member_id", serdejson.String)}, "audio": {required("joined", serdejson.Bool), required("muted", serdejson.Bool)}, "mute": {required("member_id", serdejson.String), required("muted", serdejson.Bool)},
	"request_present": {}, "grant_present": {required("member_id", serdejson.String), required("allowed", serdejson.Bool)}, "start_present": {required("title", serdejson.String), required("width", serdejson.Uint32), required("height", serdejson.Uint32)}, "stop_present": {required("source_id", serdejson.String)}, "update_present": {required("source_id", serdejson.String), required("width", serdejson.Uint32), required("height", serdejson.Uint32)}, "subscribe": {required("source_id", serdejson.String), required("source_generation", serdejson.Uint64), enumeration("tier", "hidden", "preview", "grid", "full")}, "signal": {required("to", serdejson.String), required("generation", serdejson.Uint64), required("media", serdejson.Value)},
	"request_annotation": {required("source_id", serdejson.String)}, "grant_annotation": {required("source_id", serdejson.String), required("member_id", serdejson.String), required("allowed", serdejson.Bool)}, "revoke_annotation": {required("source_id", serdejson.String), required("member_id", serdejson.String), required("blocked", serdejson.Bool)}, "annotation": {required("source_id", serdejson.String), required("source_generation", serdejson.Uint64), required("clear_epoch", serdejson.Uint64), required("grant_epoch", serdejson.Uint64), enumeration("tool", "pointer", "highlight", "pen"), pointArray("points")}, "clear_annotations": {required("source_id", serdejson.String)}, "undo_annotation": {required("source_id", serdejson.String)}, "annotations_enabled": {required("enabled", serdejson.Bool)},
}
var actionVariants = []string{"heartbeat", "recap_consent", "recap_start", "recap_pause", "recap_stop", "request_ice", "audio_applied", "admit", "reject", "role", "request_control", "grant_control", "release_control", "chat", "leave", "end", "remove", "audio", "mute", "request_present", "grant_present", "start_present", "stop_present", "update_present", "subscribe", "signal", "request_annotation", "grant_annotation", "revoke_annotation", "annotation", "clear_annotations", "undo_annotation", "annotations_enabled"}

// taggedFields delegates JSON/schema authority to the existing source parser.
// The standard decoder only buffers already-validated raw fields, retaining
// duplicate encounter order for the deferred Content payload deserializer.
func taggedFields(raw []byte, name string, variants []string, specs map[string][]serdejson.Field) (string, map[string]json.RawMessage, error) {
	tag := serdejson.Schema{Name: name, StrictUnknown: true, Fields: []serdejson.Field{{Name: "type", Kind: serdejson.VariantIdentifier, Required: true, Variants: variants}}}
	var kind string
	var payload []byte
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		if _, err := serdejson.ParseValue(raw); err != nil {
			return "", nil, err
		}
		var items []json.RawMessage
		_ = json.Unmarshal(raw, &items)
		if len(items) == 0 {
			return "", nil, errors.New("missing field `type`")
		}
		if _, err := serdejson.ParseField(items[0], tag.Fields[0]); err != nil {
			return "", nil, err
		}
		_ = json.Unmarshal(items[0], &kind)
		payload, _ = json.Marshal(items[1:])
	} else {
		fields, err := serdejson.Parse(raw, tag)
		if err != nil {
			return "", nil, err
		}
		_ = json.Unmarshal(fields["type"], &kind)
		decoder := json.NewDecoder(bytes.NewReader(raw))
		_, _ = decoder.Token()
		var out bytes.Buffer
		out.WriteByte('{')
		n := 0
		for decoder.More() {
			key, e := decoder.Token()
			if e != nil {
				return "", nil, e
			}
			var value json.RawMessage
			if e := decoder.Decode(&value); e != nil {
				return "", nil, e
			}
			if key.(string) == "type" {
				continue
			}
			if n > 0 {
				out.WriteByte(',')
			}
			n++
			k, _ := json.Marshal(key)
			out.Write(k)
			out.WriteByte(':')
			out.Write(value)
		}
		out.WriteByte('}')
		payload = out.Bytes()
	}
	fields, ok := specs[kind]
	if !ok {
		return "", nil, errors.New("unknown room action")
	}
	schema := serdejson.Schema{Name: "variant " + name, Fields: fields, DenyUnknown: len(fields) > 0}
	decoded, err := serdejson.ParseContent(payload, schema)
	if err != nil {
		return "", nil, err
	}
	return kind, decoded, nil
}
func DecodeAction(raw []byte) (Action, error) {
	kind, fields, err := taggedFields(raw, "RoomAction", actionVariants, actionFields)
	if err != nil {
		return Action{}, err
	}
	a := Action{Type: kind}
	for _, entry := range []struct {
		name  string
		value any
	}{{"epoch", &a.Epoch}, {"allow", &a.Allow}, {"member_id", &a.MemberID}, {"text", &a.Text}, {"nonce", &a.Nonce}, {"joined", &a.Joined}, {"muted", &a.Muted}, {"allowed", &a.Allowed}, {"title", &a.Title}, {"width", &a.Width}, {"height", &a.Height}, {"source_id", &a.SourceID}, {"source_generation", &a.SourceGeneration}, {"to", &a.To}, {"generation", &a.Generation}, {"blocked", &a.Blocked}, {"clear_epoch", &a.ClearEpoch}, {"grant_epoch", &a.GrantEpoch}, {"enabled", &a.Enabled}} {
		if raw, ok := fields[entry.name]; ok {
			if err := json.Unmarshal(raw, entry.value); err != nil {
				return Action{}, err
			}
		}
	}
	for _, entry := range []struct {
		name     string
		variants []string
		set      func(string)
	}{{"role", []string{"host", "viewer", "editor"}, func(s string) { a.Role = Role(s) }}, {"tier", []string{"hidden", "preview", "grid", "full"}, func(s string) { a.Tier = Tier(s) }}, {"tool", []string{"pointer", "highlight", "pen"}, func(s string) { a.Tool = Tool(s) }}} {
		if raw, ok := fields[entry.name]; ok {
			value, e := serdejson.ParseEnum(raw, entry.variants)
			if e != nil {
				return Action{}, e
			}
			entry.set(value)
		}
	}
	if raw, ok := fields["media"]; ok {
		a.Media, err = games.ParseValue(raw)
		if err != nil {
			return Action{}, err
		}
	}
	if raw, ok := fields["points"]; ok {
		var points []json.RawMessage
		_ = json.Unmarshal(raw, &points)
		a.Points = []Point{}
		for _, point := range points {
			p, err := decodePoint(point)
			if err != nil {
				return Action{}, err
			}
			a.Points = append(a.Points, p)
		}
	}
	return a, nil
}
func (a *Action) UnmarshalJSON(raw []byte) error {
	value, err := DecodeAction(raw)
	if err == nil {
		*a = value
	}
	return err
}
func decodePoint(raw []byte) (Point, error) {
	fields, err := serdejson.Parse(raw, pointSchema)
	if err != nil {
		return Point{}, err
	}
	var p Point
	for _, entry := range []struct {
		name  string
		value *float64
	}{{"x", &p.X}, {"y", &p.Y}} {
		number, e := serdejson.NormalizeNumber(string(fields[entry.name]))
		if e != nil {
			return Point{}, e
		}
		v, e := strconv.ParseFloat(string(number), 64)
		if e != nil {
			return Point{}, e
		}
		*entry.value = v
	}
	return p, nil
}
func (p *Point) UnmarshalJSON(raw []byte) error {
	value, err := decodePoint(raw)
	if err == nil {
		*p = value
	}
	return err
}
