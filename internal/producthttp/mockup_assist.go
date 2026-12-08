package producthttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/httpjson"
	"otto/internal/product"
	"otto/internal/serdejson"
)

var mockupAssistRoutes = []route{{"/api/v1/product/stories/{sid}/mockups/assist", "mockup-assist", "POST"}}

func (h *Handler) mockupAssist(w http.ResponseWriter, r *http.Request, a auth.Context, sid string) {
	fields, ok := httpjson.Decode(w, r, serdejson.Schema{Name: "MockupAssistReq", Fields: []serdejson.Field{{Name: "prompt", Kind: serdejson.String, Required: true}, refinementOption("format"), refinementOption("mockup_id"), refinementOption("provider"), refinementOption("model")}})
	if !ok {
		return
	}
	value, e := h.o.MockupAssist.Assist(r.Context(), a.EffectiveUser, sid, product.MockupAssistRequest{Prompt: *httpjson.StringField(fields, "prompt"), Format: httpjson.StringField(fields, "format"), MockupID: httpjson.StringField(fields, "mockup_id"), Provider: httpjson.StringField(fields, "provider"), Model: httpjson.StringField(fields, "model")})
	if e != nil {
		problem(w, r, e)
		return
	}
	write(w, r, 200, value)
}
