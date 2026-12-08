package producthttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/httpjson"
	"otto/internal/product"
)

func (h *Handler) sourceAction(w http.ResponseWriter, r *http.Request, a auth.Context, importing bool, p map[string]string) {
	var req product.ImportStoryReq
	if importing {
		fields, ok := httpjson.Decode(w, r, httpjson.Schema{Name: "ImportStoryReq", Fields: []httpjson.Field{{Name: "source_kind", Kind: httpjson.String, Required: true}, {Name: "account_id", Kind: httpjson.String, Required: true}, {Name: "source_key", Kind: httpjson.String, Required: true}, {Name: "cwd", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "watch_enabled", Kind: httpjson.Bool, Nullable: true, Default: true}}})
		if !ok {
			return
		}
		req = product.ImportStoryReq{SourceKind: *httpjson.StringField(fields, "source_kind"), AccountID: *httpjson.StringField(fields, "account_id"), SourceKey: *httpjson.StringField(fields, "source_key"), CWD: httpjson.StringField(fields, "cwd"), WatchEnabled: httpjson.BoolField(fields, "watch_enabled")}
	}
	ws := p["ws"]
	var err error
	if !importing {
		story, e := h.o.Repository.GetStory(r.Context(), p["sid"])
		err = e
		ws = story.WorkspaceID
	}
	if err == nil {
		err = h.roles.Check(r.Context(), a.EffectiveUser, ws, auth.Editor)
	}
	// Ownership is checked before source service can read any credential or peer.
	if err == nil {
		if importing {
			err = h.o.Service.AuthorizeAccountID(r.Context(), req.AccountID, a.EffectiveUser)
		} else {
			err = h.o.Service.AuthorizeStoryAccount(r.Context(), p["sid"], a.EffectiveUser)
		}
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	var detail product.ProductStoryDetail
	if importing {
		detail, err = h.o.Service.ImportStory(r.Context(), ws, req, a.EffectiveUser.ID)
	} else {
		detail, err = h.o.Service.RefreshStory(r.Context(), p["sid"], a.EffectiveUser.ID)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	write(w, r, 200, detail)
}
