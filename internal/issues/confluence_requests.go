// Markdown/storage request DTOs mirror otto-core/src/api/integrations.rs.
package issues

import (
	"encoding/json"
	"otto/internal/serdejson"
)

type CreateConfluencePageReq struct {
	SpaceKey string  `json:"space_key"`
	Title    string  `json:"title"`
	BodyMD   *string `json:"body_md"`
	BodyHTML *string `json:"body_html"`
	ParentID *string `json:"parent_id"`
}
type UpdateConfluencePageReq struct {
	Title       *string `json:"title"`
	BodyMD      *string `json:"body_md"`
	BodyHTML    *string `json:"body_html"`
	BaseVersion *int64  `json:"base_version"`
}
type AddConfluenceCommentReq struct {
	BodyMD   *string `json:"body_md"`
	BodyHTML *string `json:"body_html"`
}

func ConfluenceRequestSchema(create, comment bool) serdejson.Schema {
	f := []serdejson.Field{}
	optional := func(name string) serdejson.Field {
		return serdejson.Field{Name: name, Kind: serdejson.String, Nullable: true, Default: true}
	}
	name := "UpdateConfluencePageReq"
	if create {
		name = "CreateConfluencePageReq"
		f = append(f, serdejson.Field{Name: "space_key", Kind: serdejson.String, Required: true}, serdejson.Field{Name: "title", Kind: serdejson.String, Required: true})
	} else if !comment {
		f = append(f, optional("title"))
	} else {
		name = "AddConfluenceCommentReq"
	}
	f = append(f, optional("body_md"), optional("body_html"))
	if create {
		f = append(f, optional("parent_id"))
	} else if !comment {
		f = append(f, serdejson.Field{Name: "base_version", Kind: serdejson.Int64, Nullable: true, Default: true})
	}
	return serdejson.Schema{Name: name, Fields: f}
}
func (v *CreateConfluencePageReq) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, ConfluenceRequestSchema(true, false))
	if e != nil {
		return e
	}
	var next CreateConfluencePageReq
	for _, f := range []struct {
		k   string
		dst any
	}{{"space_key", &next.SpaceKey}, {"title", &next.Title}, {"body_md", &next.BodyMD}, {"body_html", &next.BodyHTML}, {"parent_id", &next.ParentID}} {
		if b, ok := fields[f.k]; ok {
			if e := json.Unmarshal(b, f.dst); e != nil {
				return e
			}
		}
	}
	*v = next
	return nil
}
func (v *UpdateConfluencePageReq) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, ConfluenceRequestSchema(false, false))
	if e != nil {
		return e
	}
	var next UpdateConfluencePageReq
	for _, f := range []struct {
		k   string
		dst any
	}{{"title", &next.Title}, {"body_md", &next.BodyMD}, {"body_html", &next.BodyHTML}, {"base_version", &next.BaseVersion}} {
		if b, ok := fields[f.k]; ok {
			if e := json.Unmarshal(b, f.dst); e != nil {
				return e
			}
		}
	}
	*v = next
	return nil
}
func (v *AddConfluenceCommentReq) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, ConfluenceRequestSchema(false, true))
	if e != nil {
		return e
	}
	var next AddConfluenceCommentReq
	for _, f := range []struct {
		k   string
		dst any
	}{{"body_md", &next.BodyMD}, {"body_html", &next.BodyHTML}} {
		if b, ok := fields[f.k]; ok {
			if e := json.Unmarshal(b, f.dst); e != nil {
				return e
			}
		}
	}
	*v = next
	return nil
}
