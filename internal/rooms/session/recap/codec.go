package recap

import (
	"bytes"
	"encoding/json"
	"errors"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"strconv"
)

func field(name string, kind serdejson.Kind) serdejson.Field {
	return serdejson.Field{Name: name, Kind: kind, Required: true}
}
func optional(name string, kind serdejson.Kind) serdejson.Field {
	return serdejson.Field{Name: name, Kind: kind, Nullable: true}
}
func enum(name string, values ...string) serdejson.Field {
	f := field(name, serdejson.Enum)
	f.Variants = values
	return f
}
func structure(name string, s *serdejson.Schema) serdejson.Field {
	f := field(name, serdejson.Struct)
	f.Schema = s
	return f
}
func array(name string, e serdejson.Field) serdejson.Field {
	f := field(name, serdejson.Array)
	f.Element = &e
	return f
}

var states = []string{"awaiting_consent", "ready", "capturing", "finalizing", "paused", "stopped"}
var metadataSchema = serdejson.Schema{Name: "RecapMetadata", Fields: []serdejson.Field{
	field("id", serdejson.String), field("owner_id", serdejson.String), field("room_id", serdejson.String), field("session_id", serdejson.String), field("session_title", serdejson.String), field("created_at", serdejson.String), field("updated_at", serdejson.String), enum("status", states...), field("capture_epoch", serdejson.Uint64), field("bytes_used", serdejson.Uint64), field("quota_bytes", serdejson.Uint64), field("last_seq", serdejson.Uint64), field("speech_available", serdejson.Bool), optional("speech_error", serdejson.String), enum("summary_status", "idle", "queued", "running", "ready", "error", "cancelled"), optional("summary_error", serdejson.String), optional("summary_through_seq", serdejson.Uint64),
}}
var draftSchema = serdejson.Schema{Name: "RecapDraft", Fields: []serdejson.Field{field("overview", serdejson.String), array("decisions", field("", serdejson.String)), array("actions", field("", serdejson.String)), array("open_questions", field("", serdejson.String)), array("coverage", field("", serdejson.String)), array("source_event_ids", field("", serdejson.Uint64))}}
var memberSchema = serdejson.Schema{Name: "RoomMember", Fields: []serdejson.Field{field("id", serdejson.String), field("name", serdejson.String), enum("role", "host", "viewer", "editor"), enum("admission", "pending", "admitted"), field("connected", serdejson.Bool), field("generation", serdejson.Uint64), field("control_requested", serdejson.Bool), field("audio_joined", serdejson.Bool), field("muted", serdejson.Bool), field("room_muted", serdejson.Bool), field("presenter_requested", serdejson.Bool), field("presenter_allowed", serdejson.Bool)}}
var messageSchema = serdejson.Schema{Name: "RoomMessage", Fields: []serdejson.Field{field("seq", serdejson.Uint64), field("member_id", serdejson.String), field("name", serdejson.String), field("text", serdejson.String), field("nonce", serdejson.String), field("created_at", serdejson.String)}}
var presentationSchema = serdejson.Schema{Name: "RoomPresentation", Fields: []serdejson.Field{field("id", serdejson.String), field("member_id", serdejson.String), field("generation", serdejson.Uint64), field("title", serdejson.String), field("width", serdejson.Uint32), field("height", serdejson.Uint32), field("clear_epoch", serdejson.Uint64)}}
var pointSchema = serdejson.Schema{Name: "RoomPoint", DenyUnknown: true, Fields: []serdejson.Field{field("x", serdejson.Float64), field("y", serdejson.Float64)}}
var annotationSchema = serdejson.Schema{Name: "RoomAnnotation", Fields: []serdejson.Field{field("id", serdejson.String), field("source_id", serdejson.String), field("source_generation", serdejson.Uint64), field("clear_epoch", serdejson.Uint64), field("grant_epoch", serdejson.Uint64), field("member_id", serdejson.String), enum("tool", "pointer", "highlight", "pen"), array("points", structure("", &pointSchema)), field("expires_at", serdejson.String)}}
var speechSchema = serdejson.Schema{Name: "RecapSpeechSegment", Fields: []serdejson.Field{field("start_ms", serdejson.Uint64), field("end_ms", serdejson.Uint64), field("text", serdejson.String)}}
var payloadSchemas = map[string][]serdejson.Field{
	"capture":             {enum("state", states...), optional("reason", serdejson.String), optional("started_at", serdejson.String)},
	"participants":        {array("members", structure("", &memberSchema))},
	"chat":                {structure("message", &messageSchema)},
	"terminal":            {field("data_base64", serdejson.String)},
	"presentation":        {field("operation", serdejson.String), structure("presentation", &presentationSchema)},
	"annotation":          {structure("annotation", &annotationSchema)},
	"annotations_cleared": {field("source_id", serdejson.String), field("clear_epoch", serdejson.Uint64)},
	"annotation_removed":  {field("source_id", serdejson.String), field("annotation_id", serdejson.String)},
	"audio_pending":       {field("member_id", serdejson.String), field("member_name", serdejson.String), field("sequence", serdejson.Uint64), field("offset_ms", serdejson.Uint64), field("duration_ms", serdejson.Uint64)},
	"speech":              {field("member_id", serdejson.String), field("member_name", serdejson.String), field("sequence", serdejson.Uint64), field("offset_ms", serdejson.Uint64), array("segments", structure("", &speechSchema))},
	"screen":              {field("source_id", serdejson.String), field("source_generation", serdejson.Uint64), field("title", serdejson.String), field("image_id", serdejson.String), field("offset_ms", serdejson.Uint64), field("text", serdejson.String)},
	"gap":                 {field("kind", serdejson.String), optional("member_id", serdejson.String), optional("source_id", serdejson.String), field("reason", serdejson.String)},
}

func selected(raw []byte, s serdejson.Schema) ([]byte, error) {
	fields, e := serdejson.Parse(raw, s)
	if e != nil {
		return nil, errors.New(e.Plain())
	}
	return canonical(s, fields)
}
func canonical(s serdejson.Schema, fields map[string]json.RawMessage) ([]byte, error) {
	o := orderedjson.New()
	for _, f := range s.Fields {
		v := fields[f.Name]
		if v == nil {
			v = json.RawMessage("null")
		}
		raw, err := canonicalField(v, f)
		if err != nil {
			return nil, err
		}
		o.Set(f.Name, json.RawMessage(raw))
	}
	return orderedjson.Marshal(o)
}
func canonicalField(raw []byte, f serdejson.Field) ([]byte, error) {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return []byte("null"), nil
	}
	switch f.Kind {
	case serdejson.Enum:
		v, e := serdejson.ParseEnum(raw, f.Variants)
		if e != nil {
			return nil, e
		}
		return orderedjson.Marshal(v)
	case serdejson.Struct:
		return selected(raw, *f.Schema)
	case serdejson.Array:
		var values []json.RawMessage
		if e := json.Unmarshal(raw, &values); e != nil {
			return nil, e
		}
		out := make([]json.RawMessage, 0, len(values))
		for _, v := range values {
			n, e := canonicalField(v, *f.Element)
			if e != nil {
				return nil, e
			}
			out = append(out, n)
		}
		return orderedjson.Marshal(out)
	case serdejson.Float64:
		n, e := serdejson.NormalizeNumber(string(raw))
		if e != nil {
			return nil, e
		}
		value, e := strconv.ParseFloat(string(n), 64)
		if e != nil {
			return nil, e
		}
		return serdejson.MarshalFloat64(value), nil
	default:
		return append([]byte(nil), raw...), nil
	}
}
func (m *Metadata) UnmarshalJSON(raw []byte) error {
	v, e := selected(raw, metadataSchema)
	if e != nil {
		return e
	}
	type plain Metadata
	var p plain
	if e = json.Unmarshal(v, &p); e == nil {
		*m = Metadata(p)
	}
	return e
}
func (d *Draft) UnmarshalJSON(raw []byte) error {
	v, e := selected(raw, draftSchema)
	if e != nil {
		return e
	}
	type plain Draft
	var p plain
	if e = json.Unmarshal(v, &p); e == nil {
		*d = Draft(p)
	}
	return e
}
func (e *Event) UnmarshalJSON(raw []byte) error {
	var payload EventData
	s := serdejson.Schema{Name: "RecapEvent", Fields: []serdejson.Field{field("seq", serdejson.Uint64), field("created_at", serdejson.String), field("capture_epoch", serdejson.Uint64), {Name: "payload", Required: true, Decode: func(raw []byte) (int, *serdejson.Error) {
		v, n, err := serdejson.DecodeFieldPrefixAtDepth(raw, serdejson.Field{Kind: serdejson.Value}, 1)
		if err != nil {
			return n, err
		}
		decoded, failure := decodePayload(v)
		if failure != nil {
			return n, &serdejson.Error{Category: serdejson.Data, Message: failure.Error()}
		}
		// Retain the already validated owned value. Parse still visits every
		// field in source order and commits the receiver only on full success.
		payload = decoded
		return n, nil
	}}}}
	fields, failure := serdejson.Parse(raw, s)
	if failure != nil {
		return errors.New(failure.Plain())
	}
	seq, _ := canonicalField(fields["seq"], s.Fields[0])
	var out Event
	_ = json.Unmarshal(seq, &out.Seq)
	_ = json.Unmarshal(fields["created_at"], &out.CreatedAt)
	_ = json.Unmarshal(fields["capture_epoch"], &out.CaptureEpoch)
	out.Payload = payload
	*e = out
	return nil
}
func decodePayload(raw []byte) (EventData, error) {
	variants := []string{"capture", "participants", "chat", "terminal", "presentation", "annotation", "annotations_cleared", "annotation_removed", "audio_pending", "speech", "screen", "gap"}
	tag := serdejson.Schema{Name: "RecapEventData", StrictUnknown: true, Fields: []serdejson.Field{{Name: "type", Kind: serdejson.VariantIdentifier, Required: true, Variants: variants}}}
	var kind string
	var payload []byte
	trim := bytes.TrimSpace(raw)
	if len(trim) > 0 && trim[0] == '[' {
		if _, e := serdejson.ParseValue(raw); e != nil {
			return EventData{}, e
		}
		var items []json.RawMessage
		_ = json.Unmarshal(raw, &items)
		if len(items) == 0 {
			return EventData{}, errors.New("missing field `type`")
		}
		if _, e := serdejson.ParseField(items[0], tag.Fields[0]); e != nil {
			return EventData{}, e
		}
		_ = json.Unmarshal(items[0], &kind)
		payload, _ = json.Marshal(items[1:])
	} else {
		fields, e := serdejson.Parse(raw, tag)
		if e != nil {
			return EventData{}, errors.New(e.Plain())
		}
		_ = json.Unmarshal(fields["type"], &kind)
		decoder := json.NewDecoder(bytes.NewReader(raw))
		_, _ = decoder.Token()
		var b bytes.Buffer
		b.WriteByte('{')
		n := 0
		for decoder.More() {
			key, err := decoder.Token()
			if err != nil {
				return EventData{}, err
			}
			var value json.RawMessage
			if err := decoder.Decode(&value); err != nil {
				return EventData{}, err
			}
			if key.(string) == "type" {
				continue
			}
			if n > 0 {
				b.WriteByte(',')
			}
			n++
			k, _ := orderedjson.Marshal(key)
			b.Write(k)
			b.WriteByte(':')
			b.Write(value)
		}
		b.WriteByte('}')
		payload = b.Bytes()
	}
	schema := serdejson.Schema{Name: "variant RecapEventData", Fields: payloadSchemas[kind]}
	fields, e := serdejson.ParseContent(payload, schema)
	if e != nil {
		return EventData{}, errors.New(e.Plain())
	}
	body, err := canonical(schema, fields)
	if err != nil {
		return EventData{}, err
	}
	// canonical already emits a complete object in source declaration order.
	// Prefix its validated tag without reparsing and re-encoding every payload
	// field (terminal bodies can be large). Both byte slices are owned here.
	quotedKind, err := orderedjson.Marshal(kind)
	if err != nil {
		return EventData{}, err
	}
	encoded := make([]byte, 0, len(body)+len(quotedKind)+8)
	encoded = append(encoded, `{"type":`...)
	encoded = append(encoded, quotedKind...)
	if len(body) > 2 {
		encoded = append(encoded, ',')
		encoded = append(encoded, body[1:]...)
	} else {
		encoded = append(encoded, '}')
	}
	return EventData{kind: kind, raw: encoded}, nil
}
