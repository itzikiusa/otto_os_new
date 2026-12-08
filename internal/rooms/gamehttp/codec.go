package gamehttp

import (
	"bytes"
	"encoding/json"
	"errors"
	"otto/internal/rooms/games"
	"otto/internal/serdejson"
)

var configSchema = serdejson.Schema{Name: "Config", DenyUnknown: true, Fields: []serdejson.Field{{Name: "game", Kind: serdejson.Enum, Variants: []string{"shooter", "kart"}, Required: true}, {Name: "map", Kind: serdejson.String, Required: true}}}
var createSchema = serdejson.Schema{Name: "Create", DenyUnknown: true, Fields: []serdejson.Field{{Name: "name", Kind: serdejson.String, Required: true}, {Name: "config", Kind: serdejson.Struct, Schema: &configSchema, Required: true}}}
var joinSchema = serdejson.Schema{Name: "Join", DenyUnknown: true, Fields: []serdejson.Field{{Name: "room_id", Kind: serdejson.String, Required: true}, {Name: "invite", Kind: serdejson.String, Required: true}, {Name: "name", Kind: serdejson.String, Required: true}}}

func parseConfig(raw []byte) (games.Config, error) {
	fields, e := serdejson.Parse(raw, configSchema)
	if e != nil {
		return games.Config{}, e
	}
	kind, e2 := serdejson.ParseEnum(fields["game"], []string{"shooter", "kart"})
	if e2 != nil {
		return games.Config{}, e2
	}
	var name string
	_ = json.Unmarshal(fields["map"], &name)
	return games.Config{Game: games.GameKind(kind), Map: name}, nil
}
func parseCommand(raw []byte) (games.Command, error) {
	// The shared Content pass establishes strict tagged-enum acceptance before
	// buffering fields; RawMessage is used only to retain duplicate encounter order.
	tagSchema := serdejson.Schema{Name: "Command", StrictUnknown: true, Fields: []serdejson.Field{{Name: "type", Kind: serdejson.VariantIdentifier, Required: true, Variants: []string{"ready", "start", "snapshot", "input", "finish", "rematch", "leave", "ping"}}}}
	var fields map[string]json.RawMessage
	var e *serdejson.Error
	var payload []byte
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		// Internally tagged enums also have Serde's positional representation.
		var items []json.RawMessage
		if _, er := serdejson.ParseValue(raw); er != nil {
			return games.Command{}, er
		}
		if er := json.Unmarshal(raw, &items); er != nil {
			return games.Command{}, er
		}
		if len(items) == 0 {
			return games.Command{}, errors.New("missing command type")
		}
		if _, er := serdejson.ParseField(items[0], tagSchema.Fields[0]); er != nil {
			return games.Command{}, er
		}
		fields = map[string]json.RawMessage{"type": items[0]}
		payload, _ = json.Marshal(items[1:])
	} else {
		fields, e = serdejson.Parse(raw, tagSchema)
		if e != nil {
			return games.Command{}, e
		}
		d := json.NewDecoder(bytes.NewReader(raw))
		_, _ = d.Token()
		var out bytes.Buffer
		out.WriteByte('{')
		count := 0
		for d.More() {
			key, er := d.Token()
			if er != nil {
				return games.Command{}, er
			}
			var v json.RawMessage
			if er = d.Decode(&v); er != nil {
				return games.Command{}, er
			}
			if key.(string) == "type" {
				continue
			}
			if count > 0 {
				out.WriteByte(',')
			}
			count++
			k, _ := json.Marshal(key)
			out.Write(k)
			out.WriteByte(':')
			out.Write(v)
		}
		out.WriteByte('}')
		payload = out.Bytes()
	}
	var kind games.CommandKind
	_ = json.Unmarshal(fields["type"], &kind)
	schema := serdejson.Schema{Name: "variant Command", DenyUnknown: true}
	add := func(name string, k serdejson.Kind) {
		schema.Fields = append(schema.Fields, serdejson.Field{Name: name, Kind: k, Required: true})
	}
	switch kind {
	case games.Ready:
		add("ready", serdejson.Bool)
	case games.Start, games.Snapshot, games.Input, games.Finish:
		add("round", serdejson.Uint64)
		add("generation", serdejson.Uint64)
		if kind == games.Snapshot || kind == games.Input {
			add("seq", serdejson.Uint64)
			add("data", serdejson.Value)
		}
		if kind == games.Finish {
			add("result", serdejson.Value)
		}
	case games.Rematch, games.Leave, games.Ping:
		// serde1.0.229 InternallyTaggedUnitVisitor consumes map extras even under
		// enum deny_unknown_fields; struct variants retain the strict policy.
		schema.DenyUnknown = false
	default:
		return games.Command{}, errors.New("invalid command")
	}
	fields, e = serdejson.ParseContent(payload, schema)
	if e != nil {
		return games.Command{}, e
	}
	c := games.Command{Type: kind}
	for _, f := range []struct {
		name string
		dst  any
	}{{"ready", &c.Ready}, {"round", &c.Round}, {"generation", &c.Generation}, {"seq", &c.Seq}} {
		if v, ok := fields[f.name]; ok {
			_ = json.Unmarshal(v, f.dst)
		}
	}
	if v, ok := fields["data"]; ok {
		c.Data, _ = games.ParseValue(v)
	}
	if v, ok := fields["result"]; ok {
		c.Result, _ = games.ParseValue(v)
	}
	return c, nil
}
