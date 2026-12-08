package mcphttp

import (
	"errors"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/mcp"
	"otto/internal/mcp/valuejson"
	"otto/internal/mcprepo"
	"reflect"
	"sort"
	"strings"
)

func (h *Handler) publicServer(c *call, server mcp.ServerDetail, policy access.AccessPolicy, cache *mcp.CallerAccess) (mcp.ServerDetail, error) {
	allowed, err := h.authorizer.AllowedUnder(c.r.Context(), cache, policy, server, c.a.EffectiveUser, []mcp.ResourceCheck{{Operation: "configure"}})
	if err != nil {
		return server, err
	}
	if !allowed[0] {
		server = redactServerConfiguration(server)
		tools, err := h.authorizer.VisibleToolsUnder(c.r.Context(), cache, policy, server, c.a.EffectiveUser)
		if err != nil {
			return server, err
		}
		server.ToolsCount = int64(len(tools))
	}
	return server, nil
}
func redactServerConfiguration(server mcp.ServerDetail) mcp.ServerDetail {
	server.Command = ""
	server.Args = []string{}
	server.Env = map[string]string{}
	server.URL = nil
	server.Headers = map[string]string{}
	server.SecretEnvKeys = []string{}
	server.SecretHeaderKeys = []string{}
	server.SharedWorkspaceIDs = []string{}
	server.HasSecret = false
	server.HealthError = nil
	return server
}
func (h *Handler) listServers(c *call) (any, error) {
	ws := c.params["wid"]
	if err := c.requireWS(ws, auth.Viewer); err != nil {
		return nil, err
	}
	servers, err := h.registry.ListForWorkspaceLibrary(c.r.Context(), ws)
	if err != nil {
		return nil, err
	}
	out := []mcp.ServerDetail{}
	cache := &mcp.CallerAccess{}
	for _, server := range servers {
		policy, err := h.resources.GetLivePolicy(c.r.Context(), access.MCPServer, server.ID)
		if err != nil {
			if domain, ok := err.(core.Error); ok && domain.Kind == core.NotFound {
				continue
			}
			return nil, err
		}
		visible, err := h.authorizer.AllowedInWorkspace(c.r.Context(), cache, policy, server, c.a.EffectiveUser, ws, []mcp.ResourceCheck{{Operation: "discover"}})
		if err != nil {
			return nil, err
		}
		if !visible[0] {
			continue
		}
		// A share does not make the caller a home configurer. In particular,
		// legacy resource policy alone would otherwise disclose config here.
		if server.WorkspaceID != ws {
			homeRole, err := h.roles.RoleOf(c.r.Context(), c.a.EffectiveUser, server.WorkspaceID)
			if err != nil {
				return nil, err
			}
			if homeRole == nil {
				public := redactServerConfiguration(server)
				tools, err := h.authorizer.VisibleToolsInWorkspace(c.r.Context(), cache, policy, server, c.a.EffectiveUser, ws)
				if err != nil {
					return nil, err
				}
				public.ToolsCount = int64(len(tools))
				out = append(out, public)
				continue
			}
		}
		public, err := h.publicServer(c, server, policy, cache)
		if err != nil {
			return nil, err
		}
		out = append(out, public)
	}
	if h.options.PrepareProviderCatalog != nil {
		h.options.PrepareProviderCatalog()
	}
	return out, nil
}
func keys(values map[string]string) []string {
	out := make([]string, 0, len(values))
	for key := range values {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}
func (h *Handler) createServer(c *call) (any, error) {
	var req mcp.CreateServerReq
	if err := decode(c, mcp.CreateServerReqSchema, &req); err != nil {
		return nil, err
	}
	if err := c.requireWS(c.params["wid"], auth.Editor); err != nil {
		return nil, err
	}
	if req.Transport != "stdio" && req.Transport != "http" && req.Transport != "sse" {
		return nil, invalid("transport must be 'stdio', 'http' or 'sse'")
	}
	if !auth.RootAuthority(c.r.Context(), c.a.EffectiveUser) {
		return nil, forbidden("only the owner can attach MCP credentials or commands")
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, invalid("server name must not be empty")
	}
	if req.Transport == "stdio" && strings.TrimSpace(req.Command) == "" {
		return nil, invalid("stdio server requires a command")
	}
	if req.Transport != "stdio" && (req.URL == nil || strings.TrimSpace(*req.URL) == "") {
		return nil, invalid(req.Transport + " server requires a url")
	}
	if message := mcp.EnvKeyError(append(keys(req.Env), keys(req.SecretEnv)...)); message != "" {
		return nil, invalid(message)
	}
	envKeys, headerKeys := keys(req.SecretEnv), keys(req.SecretHeaders)
	row := mcp.NewServerRow{WorkspaceID: c.params["wid"], Name: name, Transport: req.Transport, Command: strings.TrimSpace(req.Command), Args: req.Args, Env: req.Env, URL: req.URL, Description: req.Description, Headers: req.Headers, SecretEnvKeys: envKeys, SecretHeaderKeys: headerKeys, InjectionRisk: req.InjectionRisk, DefaultToolAccess: req.DefaultToolAccess, Enabled: req.Enabled, CreatedBy: c.a.EffectiveUser.ID}
	var server mcp.ServerDetail
	var err error
	if req.AllWorkspaces || len(req.SharedWorkspaceIDs) > 0 {
		server, err = h.registry.CreateScoped(c.r.Context(), row, mcprepo.ScopePatch{
			AllWorkspaces: &req.AllWorkspaces, SharedWorkspaceIDs: &req.SharedWorkspaceIDs, Owner: true,
		})
	} else {
		server, err = h.registry.Create(c.r.Context(), row)
	}
	if err != nil {
		return nil, err
	}
	if len(req.SecretEnv) > 0 || len(req.SecretHeaders) > 0 {
		raw, err := valuejson.Marshal(map[string]any{"env": req.SecretEnv, "headers": req.SecretHeaders})
		if err != nil {
			return nil, err
		}
		ref := "mcp-" + server.ID
		if err = h.options.Secrets.Put(ref, string(raw)); err != nil {
			return nil, err
		}
		if err = h.registry.SetSecretMeta(c.r.Context(), server.ID, &ref, envKeys, headerKeys); err != nil {
			return nil, err
		}
	}
	if _, err = h.resources.InitializeOwnerPolicy(c.r.Context(), access.MCPServer, server.ID, c.a.EffectiveUser.ID, access.OperationsFor(access.MCPServer), []string{}, access.AccessActor{RealUserID: c.a.EffectiveUser.ID}); err != nil {
		return nil, err
	}
	return h.registry.GetWithScope(c.r.Context(), server.ID)
}
func (h *Handler) getServer(c *call) (any, error) {
	server, err := h.registry.GetWithScope(c.r.Context(), c.params["id"])
	if err != nil {
		return nil, err
	}
	tools, shared, err := h.sharedServerTools(c, server)
	if err != nil {
		return nil, err
	}
	if shared {
		public := redactServerConfiguration(server)
		public.ToolsCount = int64(len(tools))
		return h.savedServerView(c, public, tools), nil
	}
	if err = c.requireResource(server, "discover", nil, auth.Viewer); err != nil {
		return nil, err
	}
	tools, err = h.authorizer.VisibleTools(c.r.Context(), server, c.a.EffectiveUser)
	if err != nil {
		return nil, err
	}
	policy, err := h.resources.GetLivePolicy(c.r.Context(), access.MCPServer, server.ID)
	if err != nil {
		return nil, err
	}
	public, err := h.publicServer(c, server, policy, &mcp.CallerAccess{})
	if err != nil {
		return nil, err
	}
	return h.savedServerView(c, public, tools), nil
}
func (h *Handler) savedServerView(c *call, public mcp.ServerDetail, tools []mcp.Tool) map[string]any {
	tools = h.options.Service.ProjectSavedToolView(c.r.Context(), public.Enabled, tools)
	return map[string]any{"server": public, "tools": tools}
}
func (h *Handler) updateServer(c *call) (any, error) {
	var req mcp.UpdateServerReq
	if err := decode(c, mcp.UpdateServerReqSchema, &req); err != nil {
		return nil, err
	}
	id := c.params["id"]
	server, err := h.registry.Get(c.r.Context(), id)
	if err != nil {
		return nil, err
	}
	if err = c.requireResource(server, "configure", nil, auth.Editor); err != nil {
		return nil, err
	}
	changes := req.Command != nil && *req.Command != server.Command || req.Args != nil && !reflect.DeepEqual(*req.Args, server.Args) || req.Env != nil && !reflect.DeepEqual(*req.Env, server.Env) || req.URL != nil && !reflect.DeepEqual(req.URL, server.URL) || req.Headers != nil && !reflect.DeepEqual(*req.Headers, server.Headers) || req.SecretEnv != nil || req.SecretHeaders != nil
	owner := auth.RootAuthority(c.r.Context(), c.a.EffectiveUser)
	if !owner && changes {
		return nil, forbidden("only the owner can change MCP credentials or commands")
	}
	if req.Runs != nil {
		if !owner {
			return nil, forbidden("only the owner can change how an MCP server runs")
		}
		return nil, invalid("changing how a saved MCP server runs is unavailable on this host")
	}
	var scope *mcprepo.ScopePatch
	if req.AllWorkspaces != nil || req.SharedWorkspaceIDs != nil {
		scope = &mcprepo.ScopePatch{AllWorkspaces: req.AllWorkspaces, SharedWorkspaceIDs: req.SharedWorkspaceIDs, Owner: owner}
		if err := h.registry.CheckScopePatch(c.r.Context(), id, *scope); err != nil {
			return nil, err
		}
	}
	var envKeys []string
	if req.Env != nil {
		envKeys = append(envKeys, keys(*req.Env)...)
	}
	if req.SecretEnv != nil {
		envKeys = append(envKeys, keys(*req.SecretEnv)...)
	}
	if message := mcp.EnvKeyError(envKeys); message != "" {
		return nil, invalid(message)
	}
	writesSecrets := req.SecretEnv != nil || req.SecretHeaders != nil
	if writesSecrets {
		lease, err := h.options.Service.LockSecrets(c.r.Context(), id)
		if err != nil {
			return nil, err
		}
		err = func() error {
			defer lease.Release()
			server, err := h.registry.Get(c.r.Context(), id)
			if err != nil {
				return err
			}
			env, headers := map[string]string{}, map[string]string{}
			if req.SecretEnv == nil || req.SecretHeaders == nil {
				env, headers, err = mcp.ResolveSecrets(server, h.options.Secrets)
				if err != nil {
					return err
				}
			}
			if req.SecretEnv != nil {
				env = *req.SecretEnv
			}
			if req.SecretHeaders != nil {
				headers = *req.SecretHeaders
			}
			raw, err := valuejson.Marshal(map[string]any{"env": env, "headers": headers})
			if err != nil {
				return err
			}
			ref := "mcp-" + id
			if err = h.options.Secrets.Put(ref, string(raw)); err != nil {
				return err
			}
			return h.registry.SetSecretMeta(c.r.Context(), id, &ref, keys(env), keys(headers))
		}()
		if err != nil {
			return nil, err
		}
		// Secret metadata is committed separately. Retire clients using the
		// preceding credentials even if the remaining fields fail to save.
		h.options.Service.EvictClient(id)
	}
	updated, scopeChanged, err := h.registry.UpdateWithScopeChange(c.r.Context(), id, mcprepo.ServerPatch{Name: req.Name, Description: req.Description, Command: req.Command, Args: req.Args, Env: req.Env, URL: req.URL, Headers: req.Headers, InjectionRisk: req.InjectionRisk, DefaultToolAccess: req.DefaultToolAccess, Enabled: req.Enabled, Scope: scope})
	if scopeChanged && h.options.OnWorkspaceScopeChanged != nil {
		h.options.OnWorkspaceScopeChanged()
	}
	if err == nil && !writesSecrets {
		h.options.Service.EvictClient(id)
	}
	return updated, err
}
func (h *Handler) deleteServer(c *call) (any, error) {
	server, err := h.configured(c)
	if err != nil {
		return nil, err
	}
	ctx := c.r.Context()
	lease, err := h.options.Service.LockSecrets(ctx, server.ID)
	if err != nil {
		return nil, err
	}
	defer lease.Release()
	// An editor can have changed the server or its credential while deletion
	// was waiting. Recheck the saved row and its current Configure authority.
	server, err = h.configured(c)
	if err != nil {
		return nil, err
	}
	if err = h.registry.Delete(ctx, server.ID); err != nil {
		return nil, err
	}
	if server.HasSecret {
		_ = h.options.Secrets.Delete("mcp-" + server.ID)
	}
	lease.Release()
	h.options.Service.EvictClient(server.ID)
	return emptyStatus(204), nil
}
func (h *Handler) configured(c *call) (mcp.ServerDetail, error) {
	server, err := h.registry.Get(c.r.Context(), c.params["id"])
	if err != nil {
		return server, err
	}
	return server, c.requireResource(server, "configure", nil, auth.Editor)
}
func (h *Handler) healthServer(c *call) (any, error) {
	server, err := h.configured(c)
	if err != nil {
		return nil, err
	}
	if _, err := h.options.Service.HealthCheck(c.r.Context(), server.ID); err != nil {
		return nil, err
	}
	return h.registry.GetWithScope(c.r.Context(), server.ID)
}
func (h *Handler) discoverServer(c *call) (any, error) {
	server, err := h.configured(c)
	if err != nil {
		return nil, err
	}
	return h.options.Service.Discover(c.r.Context(), server.ID)
}

// sharedServerTools serves by-ID reads through a live reachable share.
// Home members use the home path.
func (h *Handler) sharedServerTools(c *call, server mcp.ServerDetail) ([]mcp.Tool, bool, error) {
	ctx, user := c.r.Context(), c.a.EffectiveUser
	home, err := h.roles.RoleOf(ctx, user, server.WorkspaceID)
	if err != nil || home != nil {
		return nil, false, err
	}
	workspaces, err := h.registry.SharedWorkspaces(ctx, server.ID, user.ID)
	if err != nil || len(workspaces) == 0 {
		return nil, false, err
	}
	var firstDenial error
	for _, workspace := range workspaces {
		policy, err := c.requireSharedResource(server, workspace, "discover", nil, auth.Viewer)
		if err == nil {
			tools, err := h.authorizer.VisibleToolsInWorkspace(ctx, &mcp.CallerAccess{}, policy, server, user, workspace)
			return tools, true, err
		}
		var denial core.Error
		if !errors.As(err, &denial) || (denial.Kind != core.Forbidden && denial.Kind != core.NotFound) {
			return nil, true, err
		}
		// This candidate may have lost its share or membership since the lookup.
		if firstDenial == nil {
			firstDenial = err
		}
	}
	return nil, true, firstDenial
}
func (h *Handler) listTools(c *call) (any, error) {
	server, err := h.registry.Get(c.r.Context(), c.params["id"])
	if err != nil {
		return nil, err
	}
	if tools, shared, err := h.sharedServerTools(c, server); shared || err != nil {
		return tools, err
	}
	ctx, user := c.r.Context(), c.a.EffectiveUser
	if err = c.requireResource(server, "discover", nil, auth.Viewer); err != nil {
		return nil, err
	}
	return h.authorizer.VisibleTools(ctx, server, user)
}
func (h *Handler) invokeTool(c *call) (any, error) {
	var req mcp.InvokeReq
	if err := decode(c, mcp.InvokeReqSchema, &req); err != nil {
		return nil, err
	}
	server, err := h.registry.Get(c.r.Context(), c.params["id"])
	if err != nil {
		return nil, err
	}
	name := c.params["name"]
	workspace := server.WorkspaceID
	if req.WorkspaceID != nil && *req.WorkspaceID != workspace {
		hasScope, err := h.registry.HasWorkspaceScope(c.r.Context())
		if err != nil {
			return nil, err
		}
		if hasScope {
			workspace = *req.WorkspaceID
		}
	}
	if workspace == server.WorkspaceID {
		err = c.requireResource(server, "invoke", &name, auth.Editor)
	} else {
		_, err = c.requireSharedResource(server, workspace, "invoke", &name, auth.Editor)
	}
	if err != nil {
		return nil, err
	}
	id := c.a.EffectiveUser.ID
	return h.options.Service.Invoke(c.r.Context(), server.ID, name, req.Arguments, mcp.InvokeContext{WorkspaceID: &workspace, DryRun: req.DryRun, CallerUserID: &id, CallerKind: "ui", Direction: "outbound"})

}
