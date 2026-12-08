package mcphttp

import (
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/settings"
	"otto/internal/workspaces"
)

func (h *Handler) getSessionAttach(c *call) (any, error) {
	ws := c.params["wid"]
	if err := c.requireWS(ws, auth.Viewer); err != nil {
		return nil, err
	}
	raw, err := settings.New(h.options.Store).Get(c.r.Context(), settings.OttoMCPEnabledKey)
	if err != nil {
		return nil, err
	}
	return outObject("workspace_id", ws, "attached", settings.OttoMCPEnabledFor(raw, ws)), nil
}

var sessionAttachSchema = httpjson.Schema{Name: "SessionAttachReq", Fields: []httpjson.Field{{Name: "enabled", Kind: httpjson.Bool, Required: true}}}

func (h *Handler) setSessionAttach(c *call) (any, error) {
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := decode(c, sessionAttachSchema, &req); err != nil {
		return nil, err
	}
	ws := c.params["wid"]
	if err := c.requireWS(ws, auth.Editor); err != nil {
		return nil, err
	}
	if err := h.requireMCPFeature(c.r.Context(), c.a, access.Admin, "requires mcp:admin"); err != nil {
		return nil, err
	}
	repo := settings.New(h.options.Store)
	raw, err := repo.Get(c.r.Context(), settings.OttoMCPEnabledKey)
	if err != nil {
		return nil, err
	}
	rows, err := workspaces.New(h.options.Store).ListAll(c.r.Context())
	if err != nil {
		return nil, err
	}
	var current any
	if raw != nil {
		current, err = orderedjson.Decode(raw)
		if err != nil {
			return nil, err
		}
	}
	next := orderedjson.New()
	switch value := current.(type) {
	case bool:
		if !value {
			for _, row := range rows {
				next.Set(row.ID, false)
			}
		}
	case *orderedjson.Object:
		next = orderedjson.Clone(value).(*orderedjson.Object)
	}
	next.Set(ws, req.Enabled)
	encoded, err := orderedjson.Marshal(next)
	if err != nil {
		return nil, err
	}
	if err := repo.Put(c.r.Context(), settings.OttoMCPEnabledKey, encoded); err != nil {
		return nil, err
	}
	h.outwardAudit(c, "mcp.session_attach.toggle", &ws, outObject("enabled", req.Enabled))
	return outObject("workspace_id", ws, "attached", settings.OttoMCPEnabledFor(encoded, ws)), nil
}
