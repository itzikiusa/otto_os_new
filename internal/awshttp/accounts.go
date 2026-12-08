package awshttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/aws"
)

func (h *Handler) listAccounts(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	index := h.ssoIndex()
	accounts, e := h.o.Service.List(r.Context())
	if e != nil {
		problem(w, r, e)
		return
	}
	out := []aws.Account{}
	for _, account := range accounts {
		visible, e := aws.AccessAllowed(r.Context(), h.o.Store, a.EffectiveUser, account.ID, "discover", nil)
		if e != nil {
			problem(w, r, e)
			return
		}
		if !visible {
			continue
		}
		h.o.Service.AttachSession(index, &account)
		configure, e := aws.CanConfigure(r.Context(), h.o.Store, a.EffectiveUser, account.ID)
		if e != nil {
			problem(w, r, e)
			return
		}
		if !configure {
			account.RedactConfiguration()
		}
		out = append(out, account)
	}
	writeJSON(w, r, 200, out)
}
func (h *Handler) createAccount(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	req, ok := decode[aws.UpsertAccountRequest](w, r, upsertSchema, false)
	if !ok {
		return
	}
	value, e := h.o.Service.Create(r.Context(), a.EffectiveUser.ID, req)
	if e != nil {
		problem(w, r, e)
		return
	}
	writeJSON(w, r, 201, value)
}
func (h *Handler) getAccount(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	if _, ok := h.account(w, r, a, p["id"], "discover", nil); !ok {
		return
	}
	value, e := h.o.Service.Get(r.Context(), p["id"])
	if e != nil {
		problem(w, r, e)
		return
	}
	h.o.Service.AttachSession(h.ssoIndex(), &value)
	configure, e := aws.CanConfigure(r.Context(), h.o.Store, a.EffectiveUser, p["id"])
	if e != nil {
		problem(w, r, e)
		return
	}
	if !configure {
		value.RedactConfiguration()
	}
	writeJSON(w, r, 200, value)
}
func (h *Handler) updateAccount(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	req, ok := decode[aws.UpsertAccountRequest](w, r, upsertSchema, false)
	if !ok {
		return
	}
	value, e := h.o.Service.Update(r.Context(), p["id"], a.EffectiveUser, req)
	reply(w, r, value, e)
}
func (h *Handler) deleteAccount(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	if _, ok := h.account(w, r, a, p["id"], "configure", nil); !ok {
		return
	}
	if e := h.o.Service.Delete(r.Context(), p["id"]); e != nil {
		problem(w, r, e)
		return
	}
	w.WriteHeader(204)
}
func (h *Handler) testAccount(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	if _, ok := h.account(w, r, a, p["id"], "discover", nil); !ok {
		return
	}
	value, e := h.o.Service.Test(r.Context(), p["id"])
	if e != nil {
		problem(w, r, e)
		return
	}
	configure, e := aws.CanConfigure(r.Context(), h.o.Store, a.EffectiveUser, p["id"])
	if e != nil {
		problem(w, r, e)
		return
	}
	if !configure {
		value.Identity = nil
		if value.OK {
			value.Message = "Connection succeeded"
		} else {
			value.Message = "Connection failed"
		}
	}
	writeJSON(w, r, 200, value)
}
func (h *Handler) permissions(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "refresh")
	if !ok {
		return
	}
	refresh, ok := q.boolean(w, "refresh")
	if !ok {
		return
	}
	if _, ok := h.account(w, r, a, p["id"], "configure", nil); !ok {
		return
	}
	value, e := h.o.Service.Permissions(r.Context(), p["id"], refresh != nil && *refresh)
	reply(w, r, value, e)
}
func (h *Handler) login(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	req, ok := decode[struct {
		WorkspaceID string `json:"workspace_id"`
	}](w, r, loginSchema, false)
	if !ok {
		return
	}
	if _, ok := h.account(w, r, a, p["id"], "configure", nil); !ok {
		return
	}
	value, e := h.o.Service.Login(r.Context(), p["id"], req.WorkspaceID, a.EffectiveUser.ID)
	reply(w, r, value, e)
}
