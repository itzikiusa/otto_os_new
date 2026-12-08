package sharemanagement

import (
	"encoding/json"
	"otto/internal/serdejson"
)

type CreateShareRequest struct {
	Role            string  `json:"role"`
	TTLSeconds      *int64  `json:"ttl_secs"`
	Label           *string `json:"label"`
	RecipientEmail  *string `json:"recipient_email"`
	DurationSeconds *int64  `json:"duration_secs"`
}

var createShareSchema = serdejson.Schema{Name: "CreateShareReq", Fields: []serdejson.Field{
	{Name: "role", Kind: serdejson.String, Required: true},
	{Name: "ttl_secs", Kind: serdejson.Int64, Nullable: true, Default: true},
	{Name: "label", Kind: serdejson.String, Nullable: true, Default: true},
	{Name: "recipient_email", Kind: serdejson.String, Nullable: true, Default: true},
	{Name: "duration_secs", Kind: serdejson.Int64, Nullable: true, Default: true},
}}

func (v *CreateShareRequest) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, createShareSchema)
	if e != nil {
		return e
	}
	var next CreateShareRequest
	for key, data := range fields {
		var target any
		switch key {
		case "role":
			target = &next.Role
		case "ttl_secs":
			target = &next.TTLSeconds
		case "label":
			target = &next.Label
		case "recipient_email":
			target = &next.RecipientEmail
		case "duration_secs":
			target = &next.DurationSeconds
		default:
			continue
		}
		if e := json.Unmarshal(data, target); e != nil {
			return e
		}
	}
	*v = next
	return nil
}
