package authhttp

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/rbac"
)

func rootHuman(w http.ResponseWriter, r *http.Request, a auth.Context) bool {
	if !auth.RootAuthority(r.Context(), a.EffectiveUser) {
		problem(w, auth.RootRefusal(r.Context()))
		return false
	}
	if !human(a) {
		fail(w, core.Forbidden, "a person signed in to Otto must do this — an agent session's, MCP or share credential cannot")
		return false
	}
	return true
}
func (h *Handler) listUsers(w http.ResponseWriter, r *http.Request, a auth.Context) {
	// A configured shared guard admits Users:Admin, including nonroot people.
	// Without it the package has no grant repository and must not invent a grant.
	if !a.EffectiveUser.IsRoot && h.o.Authorize == nil {
		fail(w, core.Forbidden, "Users:Admin permission is required")
		return
	}
	users, e := h.o.Users.List(r.Context())
	if e != nil {
		problem(w, e)
		return
	}
	jsonResponse(w, 200, users)
}
func (h *Handler) createUser(w http.ResponseWriter, r *http.Request, a auth.Context) {
	v, ok := decodeObject(w, r, []string{"username", "password"}, []string{"display_name"})
	if !ok {
		return
	}
	display, ok := stringField(w, v, "display_name")
	if !ok {
		return
	}
	if !rootHuman(w, r, a) {
		return
	}
	username, password := mustString(v, "username"), mustString(v, "password")
	if strings.TrimSpace(username) == "" {
		fail(w, core.Invalid, "username must not be empty")
		return
	}
	if e := rbac.ValidatePassword(password); e != nil {
		problem(w, e)
		return
	}
	hash, e := h.o.HashPassword(password)
	if e != nil {
		problem(w, e)
		return
	}
	name := username
	if display != nil {
		name = *display
	}
	u, e := h.o.Users.Create(r.Context(), strings.TrimSpace(username), hash, name, false)
	if e != nil {
		problem(w, e)
		return
	}
	jsonResponse(w, 200, u)
}
func (h *Handler) updateUser(w http.ResponseWriter, r *http.Request, a auth.Context, id string, remove bool) {
	var display, password, current *string
	var disabled *bool
	if !remove {
		v, ok := decodeObject(w, r, nil, []string{"display_name", "password", "disabled", "current_password"})
		if !ok {
			return
		}
		if display, ok = stringField(w, v, "display_name"); !ok {
			return
		}
		if password, ok = stringField(w, v, "password"); !ok {
			return
		}
		if current, ok = stringField(w, v, "current_password"); !ok {
			return
		}
		if raw, present := v["disabled"]; present && string(raw) != "null" {
			var b bool
			if e := json.Unmarshal(raw, &b); e != nil {
				http.Error(w, "Failed to deserialize the JSON body into the target type: expected boolean for disabled", 422)
				return
			}
			disabled = &b
		}
	}
	if !rootHuman(w, r, a) {
		return
	}
	target, e := h.o.Users.Get(r.Context(), id)
	if e != nil {
		problem(w, e)
		return
	}
	if remove {
		b := true
		disabled = &b
	}
	if target.IsRoot && disabled != nil && *disabled {
		fail(w, core.Invalid, "the root user cannot be disabled")
		return
	}
	var hash *string
	if password != nil {
		if e = rbac.ValidatePassword(*password); e != nil {
			problem(w, e)
			return
		}
		if id == a.EffectiveUser.ID {
			if current == nil || *current == "" {
				fail(w, core.Invalid, "current_password is required to change your own password")
				return
			}
			key := userKey(target.Username)
			if h.login.locked(key) > 0 {
				fail(w, core.Forbidden, "too many wrong passwords for this account; try again later")
				return
			}
			record, e := h.o.Users.GetByUsername(r.Context(), target.Username)
			if e != nil {
				problem(w, e)
				return
			}
			valid, e := h.o.VerifyPassword(r.Context(), *current, record.PasswordHash)
			if errors.Is(e, rbac.ErrVerifySaturated) {
				fail(w, core.Conflict, "too many password checks in flight; retry")
				return
			}
			if e != nil {
				problem(w, e)
				return
			}
			if !valid {
				h.login.fail(key, 5, true)
				fail(w, core.Forbidden, "current password is incorrect")
				return
			}
		}
		encoded, e := h.o.HashPassword(*password)
		if e != nil {
			problem(w, e)
			return
		}
		hash = &encoded
	}
	updated, e := h.o.Users.Update(r.Context(), id, display, hash, disabled)
	if e != nil {
		problem(w, e)
		return
	}
	if hash != nil || disabled != nil && *disabled {
		if _, e = h.o.Tokens.RevokeAllForUser(r.Context(), id); e != nil {
			problem(w, e)
			return
		}
	}
	if remove {
		w.WriteHeader(204)
	} else {
		jsonResponse(w, 200, updated)
	}
}
