package sessionhttp

import (
	"errors"
	"otto/internal/httpjson"
	"otto/internal/rustutf8"
	"strconv"
	"strings"
)

func field(name string, kind httpjson.Kind) httpjson.Field {
	return httpjson.Field{Name: name, Kind: kind, Required: true}
}
func optional(name string, kind httpjson.Kind) httpjson.Field {
	return httpjson.Field{Name: name, Kind: kind, Nullable: true}
}
func schema(name string, fields ...httpjson.Field) httpjson.Schema {
	return httpjson.Schema{Name: name, DenyUnknown: true, Fields: fields}
}
func stringsField(name string) httpjson.Field {
	v := field("", httpjson.String)
	return httpjson.Field{Name: name, Kind: httpjson.Array, Required: true, Element: &v}
}
func bodySchema(name, method string) (httpjson.Schema, bool) {
	switch name {
	case "create":
		return schema("CreateRoomReq", field("name", httpjson.String)), true
	case "join":
		return schema("JoinRoomReq", field("room_id", httpjson.String), field("invite", httpjson.String), field("name", httpjson.String)), true
	case "invite":
		role := field("role", httpjson.Enum)
		role.Variants = []string{"host", "viewer", "editor"}
		return schema("RoomInviteReq", role), true
	case "ice":
		if method == "PUT" {
			return schema("RoomSettingsReq", field("public_origin", httpjson.String), stringsField("stun_urls"), stringsField("turn_urls"), field("relay_only", httpjson.Bool), optional("turn_secret", httpjson.String)), true
		}
	case "recap-settings":
		if method == "PUT" {
			return schema("RecapEngineSettings", field("whisper_executable", httpjson.String), field("whisper_model", httpjson.String), field("language", httpjson.String), field("threads", httpjson.Uint8)), true
		}
	case "recap-create":
		return schema("CreateRecapReq", httpjson.Field{Name: "allow_unavailable_speech", Kind: httpjson.Bool, Default: true}), true
	case "recap-audio":
		return schema("RecapAudioReq", field("capture_epoch", httpjson.Uint64), field("member_id", httpjson.String), field("member_generation", httpjson.Uint64), field("sequence", httpjson.Uint64), field("offset_ms", httpjson.Uint64), field("duration_ms", httpjson.Uint64), field("wav_base64", httpjson.String)), true
	case "recap-screen":
		return schema("RecapScreenReq", field("capture_epoch", httpjson.Uint64), field("source_id", httpjson.String), field("source_generation", httpjson.Uint64), field("sequence", httpjson.Uint64), field("offset_ms", httpjson.Uint64), field("jpeg_base64", httpjson.String)), true
	case "recap-gap":
		return schema("RecapGapReq", field("capture_epoch", httpjson.Uint64), field("kind", httpjson.String), optional("member_id", httpjson.String), optional("source_id", httpjson.String), field("reason", httpjson.String)), true
	}
	return httpjson.Schema{}, false
}
func formPart(raw string) string {
	var b strings.Builder
	for i := 0; i < len(raw); i++ {
		if raw[i] == '+' {
			b.WriteByte(' ')
		} else if raw[i] == '%' && i+2 < len(raw) {
			n, e := strconv.ParseUint(raw[i+1:i+3], 16, 8)
			if e == nil {
				b.WriteByte(byte(n))
				i += 2
			} else {
				b.WriteByte(raw[i])
			}
		} else {
			b.WriteByte(raw[i])
		}
	}
	return rustutf8.Lossy([]byte(b.String()))
}
func page(raw string) (uint64, uint64, error) {
	out := map[string]uint64{"after": 0, "limit": 200}
	seen := map[string]bool{}
	for _, pair := range strings.Split(raw, "&") {
		key, value, _ := strings.Cut(pair, "=")
		key = formPart(key)
		if key != "after" && key != "limit" {
			continue
		}
		if seen[key] {
			return 0, 0, errors.New("Failed to deserialize query string: duplicate field `" + key + "`")
		}
		seen[key] = true
		value = formPart(value)
		parse := value
		if strings.HasPrefix(parse, "+") {
			parse = parse[1:]
		}
		n, e := strconv.ParseUint(parse, 10, 64)
		if e != nil {
			reason := "invalid digit found in string"
			if value == "" {
				reason = "cannot parse integer from empty string"
			} else if num, ok := e.(*strconv.NumError); ok && num.Err == strconv.ErrRange {
				reason = "number too large to fit in target type"
			}
			return 0, 0, errors.New("Failed to deserialize query string: " + key + ": " + reason)
		}
		out[key] = n
	}
	return out["after"], out["limit"], nil
}
