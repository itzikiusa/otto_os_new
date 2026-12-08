package runwithotto

import (
	"encoding/json"
	"otto/internal/httpjson"
	"otto/internal/serdejson"
)

func parseRunWebhook(raw []byte) (LaunchRequest, *string, *serdejson.Error) {
	schema := LaunchSchema()
	schema.Name = "RunInboundReq"
	schema.Fields = schema.Fields[:len(schema.Fields)-1]
	schema.Fields = append(schema.Fields, serdejson.Field{Name: "callback_url", Kind: serdejson.String, Nullable: true, Default: true})
	fields, e := serdejson.Parse(raw, schema)
	if e != nil {
		return LaunchRequest{}, nil, e
	}
	callback := httpjson.StringField(fields, "callback_url")
	delete(fields, "callback_url")
	normalized, _ := json.Marshal(fields)
	launch, e := ParseLaunchRequest(normalized)
	return launch, callback, e
}
