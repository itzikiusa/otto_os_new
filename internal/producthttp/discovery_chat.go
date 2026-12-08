package producthttp

import (
	"net/http"

	"otto/internal/auth"
	"otto/internal/httpjson"
	"otto/internal/product"
	"otto/internal/serdejson"
)

var discoveryChatRoutes = []route{
	{"/api/v1/product/stories/{sid}/discovery-chats", "discovery-chats", "GET,HEAD,POST"},
	{"/api/v1/product/discovery-chats/{cid}", "discovery-chat", "GET,HEAD"},
	{"/api/v1/product/discovery-chats/{cid}/messages", "discovery-send", "POST"},
	{"/api/v1/product/discovery-chats/{cid}/stop", "discovery-stop", "POST"},
	{"/api/v1/product/discovery-chats/{cid}/archive", "discovery-archive", "POST"},
	{"/api/v1/product/discovery-chats/{cid}/apply", "discovery-apply", "POST"},
}

func (h *Handler) discoveryChat(w http.ResponseWriter, r *http.Request, a auth.Context, name string, p map[string]string) {
	ctx, user := r.Context(), a.EffectiveUser
	var value any
	var e error
	switch name {
	case "discovery-chats":
		if r.Method == "POST" {
			fields, ok := httpjson.OptionalDecode(w, r, serdejson.Schema{Name: "CreateChatReq", Fields: []serdejson.Field{refinementOption("title")}})
			if !ok {
				return
			}
			value, e = h.o.DiscoveryChat.CreateChat(ctx, user, p["sid"], product.CreateDiscoveryChatRequest{Title: httpjson.StringField(fields, "title")})
		} else {
			value, e = h.o.DiscoveryChat.ListChats(ctx, user, p["sid"])
		}
	case "discovery-chat":
		value, e = h.o.DiscoveryChat.GetChat(ctx, user, p["cid"])
	case "discovery-archive":
		value, e = h.o.DiscoveryChat.ArchiveChat(ctx, user, p["cid"])
	case "discovery-stop":
		fields, ok := httpjson.Decode(w, r, serdejson.Schema{Name: "StopTurnReq", Fields: []serdejson.Field{{Name: "turn_id", Kind: serdejson.String, Required: true}}})
		if !ok {
			return
		}
		stopped, err := h.o.DiscoveryChat.StopTurn(ctx, user, p["cid"], *httpjson.StringField(fields, "turn_id"))
		e = err
		value = struct {
			Stopped bool `json:"stopped"`
		}{stopped}
	case "discovery-send":
		fields, ok := httpjson.Decode(w, r, serdejson.Schema{Name: "SendMessageReq", Fields: []serdejson.Field{{Name: "body", Kind: serdejson.String, Required: true}, refinementOption("turn_id"), refinementOption("provider"), refinementOption("model")}})
		if !ok {
			return
		}
		value, e = h.o.DiscoveryChat.SendMessage(ctx, user, p["cid"], product.SendDiscoveryChatRequest{Body: *httpjson.StringField(fields, "body"), TurnID: httpjson.StringField(fields, "turn_id"), Provider: httpjson.StringField(fields, "provider"), Model: httpjson.StringField(fields, "model")})
	case "discovery-apply":
		fields, ok := httpjson.Decode(w, r, serdejson.Schema{Name: "ApplyReq", Fields: []serdejson.Field{{Name: "action", Kind: serdejson.Value, Required: true}}})
		if !ok {
			return
		}
		value, e = h.o.DiscoveryChat.ApplyAction(ctx, user, p["cid"], fields["action"])
	}
	if e != nil {
		problem(w, r, e)
		return
	}
	write(w, r, 200, value)
}
