package producthttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/httpjson"
	"otto/internal/product"
	"otto/internal/serdejson"
	"strings"
)

var sessionContextRoutes = []route{
	{"/api/v1/workspaces/{ws}/product/stories/{sid}/inject-session", "context-inject-session", "POST"},
	{"/api/v1/sessions/{session_id}/attach-product", "context-attach-product", "POST"},
}

func (h *Handler) sessionContext(w http.ResponseWriter, r *http.Request, a auth.Context, name string, p map[string]string) {
	schema := serdejson.Schema{Name: "AttachProductReq", Fields: []serdejson.Field{{Name: "story_id", Kind: serdejson.String, Required: true}}}
	if name == "context-inject-session" {
		schema = serdejson.Schema{Name: "InjectSessionReq", Fields: []serdejson.Field{{Name: "provider", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "model", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "cwd", Kind: serdejson.String, Nullable: true, Default: true}}}
	}
	fields, ok := httpjson.Decode(w, r, schema)
	if !ok {
		return
	}
	bearer := r.Header.Get("Authorization")
	if strings.HasPrefix(bearer, "Bearer ") || strings.HasPrefix(bearer, "bearer ") {
		bearer = bearer[7:]
	}
	if name == "context-inject-session" {
		row, err := h.o.Launcher.InjectSession(r.Context(), a.EffectiveUser, p["ws"], p["sid"], product.InjectSessionRequest{Provider: httpjson.StringField(fields, "provider"), Model: httpjson.StringField(fields, "model"), CWD: httpjson.StringField(fields, "cwd")}, bearer)
		if err != nil {
			problem(w, r, err)
			return
		}
		write(w, r, 200, row)
		return
	}
	row, err := h.o.Launcher.AttachProduct(r.Context(), a.EffectiveUser, p["session_id"], *httpjson.StringField(fields, "story_id"), bearer)
	if err != nil {
		problem(w, r, err)
		return
	}
	write(w, r, 200, row)
}
