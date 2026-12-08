package insightsroute

import "otto/internal/serdejson"

var ConfigSchema = serdejson.Schema{Name: "InsightsConfig", Fields: []serdejson.Field{{Name: "daily", Kind: serdejson.Bool, Default: true}, {Name: "weekly", Kind: serdejson.Bool, Default: true}, {Name: "monthly", Kind: serdejson.Bool, Default: true}, {Name: "provider", Kind: serdejson.String, Default: true}, {Name: "model", Kind: serdejson.String, Default: true}}}

var RunSchema = serdejson.Schema{Name: "RunReq", Fields: []serdejson.Field{{Name: "period", Kind: serdejson.String, Required: true}, {Name: "offset", Kind: serdejson.Int64, Default: true}}}
