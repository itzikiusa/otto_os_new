package sessionshttp

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/filesystemhttp"
	"otto/internal/sessionmodel"
	"otto/internal/sessionnested"
	"otto/internal/sessionnetwork"
	"otto/internal/slashcommands"
	"strings"
)

func (h *handler) auxRead(w http.ResponseWriter, r *http.Request, a auth.Context, rt route) {
	path := ""
	if rt.action == "files-browse" || rt.action == "files-read" {
		var failure string
		path, failure = filesystemhttp.SessionRelativeQuery(r.URL.RawQuery)
		if failure != "" {
			httpjsonQuery(w, r, failure)
			return
		}
	}
	s, e := h.o.Manager.Get(r.Context(), rt.id)
	if e != nil {
		problem(w, r, e)
		return
	}
	if rt.action == "network" {
		if e = h.o.Policy.Session(r.Context(), a, s); e != nil {
			problem(w, r, e)
			return
		}
		if e = h.o.Policy.Workspace(r.Context(), a, s.WorkspaceID, auth.Viewer); e != nil {
			problem(w, r, e)
			return
		}
		v, e := h.networkStatus(r.Context(), a, s)
		respond(w, r, v, e)
		return
	}
	if e = h.o.Policy.Workspace(r.Context(), a, s.WorkspaceID, auth.Viewer); e != nil {
		problem(w, r, e)
		return
	}
	if e = h.o.Policy.Session(r.Context(), a, s); e != nil {
		problem(w, r, e)
		return
	}
	if rt.action == "slash-commands" {
		home, codex := "/", "/.codex"
		if h.o.SlashRoots != nil {
			home, codex = h.o.SlashRoots()
		} else {
			if v, ok := os.LookupEnv("HOME"); ok {
				home = v
			}
			if v, ok := os.LookupEnv("CODEX_HOME"); ok {
				codex = v
			} else {
				codex = slashJoin(home, ".codex")
			}
		}
		cwd := s.CWD
		var meta map[string]json.RawMessage
		if json.Unmarshal(s.Meta, &meta) == nil {
			var nested string
			if json.Unmarshal(meta["nested_cwd"], &nested) == nil && string(meta["nested_cwd"]) != "null" {
				cwd = nested
			}
		}
		respond(w, r, slashcommands.List(sessionnested.EffectiveProvider(s), cwd, home, codex), nil)
		return
	}
	if strings.TrimSpace(s.CWD) == "" {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "this session has no working folder"})
		return
	}
	if h.o.Files == nil {
		problem(w, r, core.Error{Kind: core.Internal, Detail: "session filesystem service is not configured"})
		return
	}
	if rt.action == "files-browse" {
		v, e := h.o.Files.Browse(r.Context(), s.CWD, path, !a.EffectiveUser.IsRoot)
		respond(w, r, v, e)
	} else {
		v, e := h.o.Files.Read(r.Context(), s.CWD, path, !a.EffectiveUser.IsRoot)
		respond(w, r, v, e)
	}
}
func slashJoin(base, child string) string {
	if base == "" {
		return child
	}
	if strings.HasSuffix(base, "/") {
		return base + child
	}
	return base + "/" + child
}
func httpjsonQuery(w http.ResponseWriter, r *http.Request, s string) {
	body := "Failed to deserialize query string: " + strings.TrimPrefix(s, "invalid: ")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(400)
	if r.Method != "HEAD" {
		w.Write([]byte(body))
	}
}

type sessionNetworkStatus struct {
	sessionnetwork.Status
	SelectedProfileID *string `json:"selected_profile_id"`
	RestartRequired   bool    `json:"restart_required"`
}

func (h *handler) networkStatus(ctx context.Context, a auth.Context, s sessionmodel.Session) (sessionNetworkStatus, error) {
	out := sessionNetworkStatus{Status: h.o.Manager.NetworkStatus(s.ID)}
	if h.o.NetworkStore == nil {
		return out, core.Error{Kind: core.Internal, Detail: "session network repository is not configured"}
	}
	if e := access.NewGrantsRepo(h.o.NetworkStore).CheckGlobal(ctx, a.EffectiveUser, access.Connections, access.View, "Connections access required"); e != nil {
		return out, e
	}
	var meta map[string]json.RawMessage
	json.Unmarshal(s.Meta, &meta)
	raw, ok := meta["network_profile_id"]
	if ok && string(raw) != "null" {
		var id string
		if json.Unmarshal(raw, &id) != nil {
			return out, core.Error{Kind: core.Invalid, Detail: "invalid session network profile"}
		}
		out.SelectedProfileID = &id
	}
	repo := sessionnetwork.NewRepo(h.o.NetworkStore)
	var selected *sessionnetwork.Profile
	if out.SelectedProfileID != nil {
		p, e := repo.Get(ctx, *out.SelectedProfileID)
		if e != nil {
			return out, e
		}
		if p.WorkspaceID != s.WorkspaceID {
			return out, forbidden("network profile workspace mismatch")
		}
		if _, e = sessionnetwork.Authorize(ctx, h.o.NetworkStore, a.EffectiveUser, p); e != nil {
			return out, e
		}
		selected = &p
	}
	if out.ProfileID != nil {
		p, e := repo.Get(ctx, *out.ProfileID)
		if e != nil {
			return out, e
		}
		if _, e = sessionnetwork.Authorize(ctx, h.o.NetworkStore, a.EffectiveUser, p); e != nil {
			return out, e
		}
	}
	out.RestartRequired = !sameNetworkID(out.ProfileID, out.SelectedProfileID) || selected != nil && (out.ProfileVersion == nil || *out.ProfileVersion != selected.Version)
	if out.Status.Status == "disabled" && selected != nil {
		out.Status.Status = "stopped"
		out.ProfileName = &selected.Name
	}
	return out, nil
}
func sameNetworkID(a, b *string) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}
