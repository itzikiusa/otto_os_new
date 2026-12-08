package producthttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/httpjson"
	"otto/internal/product"
	"otto/internal/serdejson"
)

var refinementRoutes = []route{
	{"/api/v1/product/stories/{sid}/refinement-threads", "refine-threads", "GET,HEAD,POST"},
	{"/api/v1/product/refinement-threads/{tid}", "refine-thread", "GET,HEAD"},
	{"/api/v1/product/refinement-threads/{tid}/messages", "refine-send", "POST"},
	{"/api/v1/product/refinement-threads/{tid}/stop", "refine-stop", "POST"},
	{"/api/v1/product/refinement-threads/{tid}/archive", "refine-archive", "POST"},
}

func refinementOption(name string) serdejson.Field {
	return serdejson.Field{Name: name, Kind: serdejson.String, Nullable: true, Default: true}
}
func (h *Handler) refinement(w http.ResponseWriter, r *http.Request, a auth.Context, name string, p map[string]string) {
	ctx, user := r.Context(), a.EffectiveUser
	var value any
	var e error
	switch name {
	case "refine-threads":
		if r.Method == "POST" {
			fields, ok := httpjson.OptionalDecode(w, r, serdejson.Schema{Name: "CreateThreadReq", Fields: []serdejson.Field{refinementOption("discovery_run_id"), refinementOption("title")}})
			if !ok {
				return
			}
			value, e = h.o.Refinement.CreateThread(ctx, user, p["sid"], product.CreateRefinementRequest{DiscoveryRunID: httpjson.StringField(fields, "discovery_run_id"), Title: httpjson.StringField(fields, "title")})
		} else {
			value, e = h.o.Refinement.ListThreads(ctx, user, p["sid"])
		}
	case "refine-thread":
		value, e = h.o.Refinement.GetThread(ctx, user, p["tid"])
	case "refine-archive":
		value, e = h.o.Refinement.ArchiveThread(ctx, user, p["tid"])
	case "refine-stop":
		fields, ok := httpjson.Decode(w, r, serdejson.Schema{Name: "StopTurnReq", Fields: []serdejson.Field{{Name: "turn_id", Kind: serdejson.String, Required: true}}})
		if !ok {
			return
		}
		stopped, err := h.o.Refinement.StopTurn(ctx, user, p["tid"], *httpjson.StringField(fields, "turn_id"))
		e = err
		value = struct {
			Stopped bool `json:"stopped"`
		}{stopped}
	case "refine-send":
		fields, ok := httpjson.Decode(w, r, serdejson.Schema{Name: "SendMessageReq", Fields: []serdejson.Field{{Name: "body", Kind: serdejson.String, Required: true}, refinementOption("turn_id"), refinementOption("provider"), refinementOption("model")}})
		if !ok {
			return
		}
		value, e = h.o.Refinement.SendMessage(ctx, user, p["tid"], product.SendRefinementRequest{Body: *httpjson.StringField(fields, "body"), TurnID: httpjson.StringField(fields, "turn_id"), Provider: httpjson.StringField(fields, "provider"), Model: httpjson.StringField(fields, "model")})
	}
	if e != nil {
		problem(w, r, e)
		return
	}
	write(w, r, 200, value)
}
