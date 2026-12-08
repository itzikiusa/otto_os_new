// Package canvas owns Canvas scene contracts and the pure source assist helpers.
// SQLite scene authority and scratch materialization remain separate concerns.
package canvas

import (
	"encoding/json"
	"errors"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
)

type CreateSceneReq struct {
	Title    string          `json:"title"`
	Doc      json.RawMessage `json:"doc,omitempty"`
	StoryID  *string         `json:"story_id,omitempty"`
	Provider *string         `json:"provider,omitempty"`
	Section  *string         `json:"section,omitempty"`
}
type UpdateSceneReq struct {
	Title     *string         `json:"title,omitempty"`
	Doc       json.RawMessage `json:"doc,omitempty"`
	Thumbnail *string         `json:"thumbnail,omitempty"`
	Provider  *string         `json:"provider,omitempty"`
	Section   *string         `json:"section,omitempty"`
	StoryID   *string         `json:"story_id,omitempty"`
}

func rawRequest(raw []byte, name string, fields []serdejson.Field) (map[string]json.RawMessage, error) {
	values, err := serdejson.Parse(raw, serdejson.Schema{Name: name, Fields: fields})
	if err != nil {
		return nil, errors.New(err.Plain())
	}
	return values, nil
}
func stringField(fields map[string]json.RawMessage, key string) *string {
	raw, ok := fields[key]
	if !ok || string(raw) == "null" {
		return nil
	}
	var s string
	_ = json.Unmarshal(raw, &s)
	return &s
}
func optional(name string) serdejson.Field {
	return serdejson.Field{Name: name, Kind: serdejson.String, Nullable: true, Default: true}
}
func rawField() serdejson.Field {
	return serdejson.Field{Name: "doc", Kind: serdejson.IgnoredAny, Nullable: true, Default: true}
}
func nonNullRaw(values map[string]json.RawMessage) json.RawMessage {
	raw := values["doc"]
	if string(raw) == "null" {
		return nil
	}
	return raw
}
func (r *CreateSceneReq) UnmarshalJSON(raw []byte) error {
	values, err := rawRequest(raw, "CreateSceneReq", []serdejson.Field{{Name: "title", Kind: serdejson.String, Required: true}, rawField(), optional("story_id"), optional("provider"), optional("section")})
	if err != nil {
		return err
	}
	*r = CreateSceneReq{Title: *stringField(values, "title"), Doc: nonNullRaw(values), StoryID: stringField(values, "story_id"), Provider: stringField(values, "provider"), Section: stringField(values, "section")}
	return nil
}
func (r *UpdateSceneReq) UnmarshalJSON(raw []byte) error {
	values, err := rawRequest(raw, "UpdateSceneReq", []serdejson.Field{optional("title"), rawField(), optional("thumbnail"), optional("provider"), optional("section"), optional("story_id")})
	if err != nil {
		return err
	}
	*r = UpdateSceneReq{Title: stringField(values, "title"), Doc: nonNullRaw(values), Thumbnail: stringField(values, "thumbnail"), Provider: stringField(values, "provider"), Section: stringField(values, "section"), StoryID: stringField(values, "story_id")}
	return nil
}
func RawDoc(doc json.RawMessage) string { return string(doc) }
func EmptyDoc(title string) *orderedjson.Object {
	o := orderedjson.New()
	for _, e := range []orderedjson.Entry{{Key: "type", Value: "otto-canvas"}, {Key: "version", Value: json.Number("1")}, {Key: "format", Value: "mermaid"}, {Key: "title", Value: title}, {Key: "source", Value: ""}} {
		o.Set(e.Key, e.Value)
	}
	return o
}

type AssistResult struct {
	Excalidraw *json.RawMessage `json:"excalidraw,omitempty"`
	Mermaid    *string          `json:"mermaid"`
	D2         *string          `json:"d2,omitempty"`
	Format     string           `json:"format"`
	Nodes      []any            `json:"nodes"`
	Edges      []any            `json:"edges"`
	Note       string           `json:"note"`
}
