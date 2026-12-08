package mcphttp

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"strings"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/mcp"
	"otto/internal/mcprepo"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"otto/internal/sessionmcp"
)

type LegacyOptions struct {
	Options
	Launchers *sessionmcp.Launchers
}
type legacyState struct {
	repo      *mcprepo.Legacy
	launchers *sessionmcp.Launchers
}

// NewLegacy binds only the four source native-launcher routes. The same MCP
// service owns secret locks/resource authority; launch files use the manager's
// actual Launchers instance. Ordinary control-plane handlers are unchanged.
func NewLegacy(options LegacyOptions) (*Handler, error) {
	if options.Launchers == nil {
		return nil, errors.New("legacy MCP HTTP requires the actual shared session launchers")
	}
	h, err := New(options.Options)
	if err != nil {
		return nil, err
	}
	h.legacy = &legacyState{repo: mcprepo.NewLegacy(options.Store), launchers: options.Launchers}
	h.routes = nil
	h.add("GET", "/workspaces/{id}/mcp-servers", h.listLegacy)
	h.add("POST", "/workspaces/{id}/mcp-servers", h.createLegacy)
	h.add("PATCH", "/mcp-servers/{id}", h.updateLegacy)
	h.add("DELETE", "/mcp-servers/{id}", h.deleteLegacy)
	return h, nil
}

type legacyCreate struct {
	Name      string            `json:"name"`
	Command   string            `json:"command"`
	Args      []string          `json:"args"`
	Env       map[string]string `json:"env"`
	SecretEnv map[string]string `json:"secret_env"`
	Enabled   bool              `json:"enabled"`
}
type legacyUpdate struct {
	Name      *string            `json:"name"`
	Command   *string            `json:"command"`
	Args      *[]string          `json:"args"`
	Env       *map[string]string `json:"env"`
	SecretEnv *map[string]string `json:"secret_env"`
	Enabled   *bool              `json:"enabled"`
}

var legacyCreateSchema = serdejson.Schema{Name: "CreateMcpServerReq", Fields: []serdejson.Field{
	{Name: "name", Kind: serdejson.String, Required: true}, {Name: "command", Kind: serdejson.String, Required: true},
	{Name: "args", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.String}},
	{Name: "env", Kind: serdejson.Map, Default: true, Element: &serdejson.Field{Kind: serdejson.String}},
	{Name: "secret_env", Kind: serdejson.Map, Default: true, Element: &serdejson.Field{Kind: serdejson.String}},
	{Name: "enabled", Kind: serdejson.Bool, Default: true},
}}
var legacyUpdateSchema = serdejson.Schema{Name: "UpdateMcpServerReq", Fields: []serdejson.Field{
	{Name: "name", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "command", Kind: serdejson.String, Nullable: true, Default: true},
	{Name: "args", Kind: serdejson.Array, Nullable: true, Default: true, Element: &serdejson.Field{Kind: serdejson.String}},
	{Name: "env", Kind: serdejson.Map, Nullable: true, Default: true, Element: &serdejson.Field{Kind: serdejson.String}},
	{Name: "secret_env", Kind: serdejson.Map, Nullable: true, Default: true, Element: &serdejson.Field{Kind: serdejson.String}},
	{Name: "enabled", Kind: serdejson.Bool, Nullable: true, Default: true},
}}

func (h *Handler) legacyResource(c *call, id, operation string) error {
	server, err := h.registry.Get(c.r.Context(), id)
	if err != nil {
		return err
	}
	allowed, err := h.authorizer.ResourceAllowed(c.r.Context(), server, c.a.EffectiveUser, "discover", nil)
	if err != nil {
		return err
	}
	if !allowed {
		return core.Error{Kind: core.NotFound, Detail: "MCP server"}
	}
	allowed, err = h.authorizer.ResourceAllowed(c.r.Context(), server, c.a.EffectiveUser, operation, nil)
	if err != nil {
		return err
	}
	if !allowed {
		return forbidden("MCP resource operation denied")
	}
	return nil
}
func (h *Handler) listLegacy(c *call) (any, error) {
	if err := c.requireWS(c.params["id"], auth.Viewer); err != nil {
		return nil, err
	}
	rows, err := h.legacy.repo.ListForWorkspace(c.r.Context(), c.params["id"])
	if err != nil {
		return nil, err
	}
	visible := []mcp.LegacyServer{}
	for _, row := range rows {
		if h.legacyResource(c, row.ID, "discover") != nil {
			continue
		}
		if h.legacyResource(c, row.ID, "configure") != nil {
			row.Command = ""
			row.Args = []string{}
			row.Env = map[string]string{}
			row.SecretRef = nil
			row.SecretEnvKeys = []string{}
		}
		visible = append(visible, row)
	}
	return visible, nil
}
func (h *Handler) createLegacy(c *call) (any, error) {
	req := legacyCreate{Args: []string{}, Env: map[string]string{}, SecretEnv: map[string]string{}}
	if err := decode(c, legacyCreateSchema, &req); err != nil {
		return nil, err
	}
	if err := c.requireWS(c.params["id"], auth.Editor); err != nil {
		return nil, err
	}
	if !auth.RootAuthority(c.r.Context(), c.a.EffectiveUser) {
		return nil, forbidden("only the owner can attach MCP credentials or commands")
	}
	name, command := strings.TrimSpace(req.Name), strings.TrimSpace(req.Command)
	if name == "" {
		return nil, invalid("mcp server name must not be empty")
	}
	if command == "" {
		return nil, invalid("mcp server command must not be empty")
	}
	if message := mcp.EnvKeyError(append(keys(req.Env), keys(req.SecretEnv)...)); message != "" {
		return nil, invalid(message)
	}
	env := maps.Clone(req.Env)
	for key := range req.SecretEnv {
		delete(env, key)
	}
	lease, err := sessionmcp.ActivationGate().Write(c.r.Context())
	if err != nil {
		return nil, err
	}
	defer lease.Release()
	var stagedRef *string
	var prepareSecrets func(string) (*string, []string, error)
	if len(req.SecretEnv) > 0 {
		prepareSecrets = func(id string) (*string, []string, error) {
			if _, found, err := h.options.Secrets.Get("mcp-" + id); err != nil {
				return nil, nil, err
			} else if found {
				return nil, nil, core.Error{Kind: core.Conflict, Detail: "Direct MCP secret reference already exists"}
			}
			ref, keys, err := h.storeLegacySecrets(id, orderedjson.New(), req.SecretEnv)
			stagedRef = ref
			return ref, keys, err
		}
	}
	row, err := h.legacy.repo.CreateNative(c.r.Context(), mcp.NewLegacyServer{
		WorkspaceID: c.params["id"], Name: name, Command: command, Args: req.Args,
		Env: env, Enabled: req.Enabled, CreatedBy: c.a.EffectiveUser.ID,
	}, prepareSecrets)
	if err != nil {
		if stagedRef != nil && h.options.Secrets.Delete(*stagedRef) != nil {
			slog.Warn("failed to remove staged Direct MCP credentials")
		}
		return nil, err
	}
	return row, nil
}
func (h *Handler) updateLegacy(c *call) (any, error) {
	var req legacyUpdate
	if err := decode(c, legacyUpdateSchema, &req); err != nil {
		return nil, err
	}
	activation, err := sessionmcp.ActivationGate().Write(c.r.Context())
	if err != nil {
		return nil, err
	}
	defer activation.Release()
	id := c.params["id"]
	existing, err := h.legacy.repo.Get(c.r.Context(), id)
	if err != nil {
		return nil, err
	}
	if err = h.legacyResource(c, id, "configure"); err != nil {
		return nil, err
	}
	if err = c.requireWS(existing.WorkspaceID, auth.Editor); err != nil {
		return nil, err
	}
	changed := req.Command != nil && *req.Command != existing.Command || req.Args != nil && !reflect.DeepEqual(*req.Args, existing.Args) || req.Env != nil && !reflect.DeepEqual(*req.Env, existing.Env) || req.SecretEnv != nil
	if !auth.RootAuthority(c.r.Context(), c.a.EffectiveUser) && changed {
		return nil, forbidden("only the owner can change MCP credentials or commands")
	}
	name, command := req.Name, req.Command
	if name != nil {
		value := strings.TrimSpace(*name)
		if value == "" {
			return nil, invalid("mcp server name must not be empty")
		}
		name = &value
	}
	if command != nil {
		value := strings.TrimSpace(*command)
		if value == "" {
			return nil, invalid("mcp server command must not be empty")
		}
		command = &value
	}
	supplied := []string{}
	if req.Env != nil {
		supplied = append(supplied, keys(*req.Env)...)
	}
	if req.SecretEnv != nil {
		supplied = append(supplied, keys(*req.SecretEnv)...)
	}
	if message := mcp.EnvKeyError(supplied); message != "" {
		return nil, invalid(message)
	}
	secretKeys := existing.SecretEnvKeys
	if req.SecretEnv != nil {
		secretKeys = keys(*req.SecretEnv)
	}
	env := req.Env
	if env != nil {
		copy := maps.Clone(*env)
		for _, key := range secretKeys {
			delete(copy, key)
		}
		env = &copy
	}
	var blob *orderedjson.Object
	if req.SecretEnv != nil {
		lock, err := h.options.Service.LockSecrets(c.r.Context(), id)
		if err != nil {
			return nil, err
		}
		defer lock.Release()
		blob, err = h.readLegacySecrets(id)
		if err != nil {
			slog.Warn("mcp server PATCH refused", "server", id, "error", err)
			return statusBody{status: 503, body: outObject("code", "keychain_unavailable", "message", "Keychain unavailable")}, nil
		}
	}
	row, err := h.legacy.repo.Update(c.r.Context(), id, mcprepo.LegacyPatch{Name: name, Command: command, Args: req.Args, Env: env, Enabled: req.Enabled})
	if err != nil {
		return nil, err
	}
	if req.SecretEnv != nil {
		row, err = h.writeLegacySecrets(c, id, blob, *req.SecretEnv)
		if err != nil {
			return nil, err
		}
	}
	if existing.Enabled && !row.Enabled || existing.Name != row.Name {
		h.legacy.launchers.SweepLauncherEnvFiles(c.r.Context(), existing.Name)
	}
	return row, nil
}
func (h *Handler) deleteLegacy(c *call) (any, error) {
	lease, err := sessionmcp.ActivationGate().Write(c.r.Context())
	if err != nil {
		return nil, err
	}
	defer lease.Release()
	id := c.params["id"]
	existing, err := h.legacy.repo.Get(c.r.Context(), id)
	if err != nil {
		return nil, err
	}
	if err = h.legacyResource(c, id, "configure"); err != nil {
		return nil, err
	}
	if err = c.requireWS(existing.WorkspaceID, auth.Editor); err != nil {
		return nil, err
	}
	if err = h.legacy.repo.Delete(c.r.Context(), id); err != nil {
		return nil, err
	}
	_ = h.options.Secrets.Delete("mcp-" + id)
	h.legacy.launchers.SweepLauncherEnvFiles(c.r.Context(), existing.Name)
	return emptyStatus(204), nil
}
func (h *Handler) readLegacySecrets(id string) (*orderedjson.Object, error) {
	raw, found, err := h.options.Secrets.Get("mcp-" + id)
	if err != nil {
		return nil, fmt.Errorf("Keychain read for mcp server %s failed: %w", id, err)
	}
	if !found {
		return orderedjson.New(), nil
	}
	value, err := orderedjson.Decode([]byte(raw))
	if err == nil {
		if object, ok := value.(*orderedjson.Object); ok {
			return object, nil
		}
	}
	return nil, fmt.Errorf("the stored secrets of mcp server %s don't parse", id)
}
func (h *Handler) writeLegacySecrets(c *call, id string, blob *orderedjson.Object, incoming map[string]string) (mcp.LegacyServer, error) {
	ref, keys, err := h.storeLegacySecrets(id, blob, incoming)
	if err != nil {
		return mcp.LegacyServer{}, err
	}
	return h.legacy.repo.SetSecretMeta(c.r.Context(), id, ref, keys)
}

func (h *Handler) storeLegacySecrets(id string, blob *orderedjson.Object, incoming map[string]string) (*string, []string, error) {
	previous, _ := blob.Get("env")
	merged := map[string]string{}
	for key, value := range incoming {
		if value != "" {
			merged[key] = value
		} else if old, ok := legacyField(previous, key).(string); ok {
			merged[key] = old
		}
	}
	blob.Set("env", merged)
	headers, _ := blob.Get("headers")
	headerObject, _ := headers.(*orderedjson.Object)
	ref := "mcp-" + id
	var storedRef *string
	if len(merged) == 0 && (headerObject == nil || headerObject.Len() == 0) {
		if err := h.options.Secrets.Delete(ref); err != nil {
			return nil, nil, err
		}
	} else {
		raw, err := orderedjson.Marshal(blob)
		if err != nil {
			return nil, nil, err
		}
		if err = h.options.Secrets.Put(ref, string(raw)); err != nil {
			return nil, nil, err
		}
		storedRef = &ref
	}
	return storedRef, keys(merged), nil
}
func legacyField(value any, key string) any {
	if object, ok := value.(*orderedjson.Object); ok {
		value, _ := object.Get(key)
		return value
	}
	return nil
}
