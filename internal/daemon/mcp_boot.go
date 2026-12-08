package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/mcp"
	"otto/internal/sessionmcp"
	"otto/internal/state"
	"otto/internal/websocket"
)

// mcpBoot owns pre-manager event/MCP lifetimes. The application must stop and
// join its manager and MCP HTTP/background consumers before Close; Store/Auth
// are borrowed. options is the captured options value to pass to mountSessions.
// Root composes outward runtime after its actual Design Hall store exists and
// records recovery through foundation.restoreSessions(actualManager).
type mcpBoot struct {
	bus               *events.Bus
	sockets           *websocket.Events
	foundation        *mcpFoundation
	sessionMCP        *sessionmcp.Service
	launchers         *sessionmcp.Launchers
	options           BootOptions
	installedDisabled bool
	once              sync.Once
}

const envMCPEdition = "OTTO_MCP_EDITION"

func composeMCPBoot(ctx context.Context, router *gin.Engine, store *state.Store, tokens *auth.Repo, options BootOptions) (owner *mcpBoot, err error) {
	if ctx == nil || router == nil || store == nil || tokens == nil {
		return nil, errors.New("MCP boot requires actual context, router, state and auth")
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	var home string
	var ok bool
	if options.Home != nil {
		home, ok = options.Home()
	} else {
		home, err = os.UserHomeDir()
		ok = err == nil
	}
	if !ok || !filepath.IsAbs(home) {
		return nil, errors.New("MCP boot requires captured absolute HOME")
	}
	options.Home = func() (string, bool) { return home, true }
	if options.Environment == nil {
		options.Environment = os.Environ()
	}
	options.Environment = append([]string{}, options.Environment...)
	// A private pre-manager injection may only come from this composition. Never
	// inherit an unrelated prior owner's internal service from a reused options value.
	options.sessionMCP = nil
	edition, _ := lookupEnvFrom(options.Environment)(envMCPEdition)
	owner = &mcpBoot{options: options, installedDisabled: !mcp.ProviderTransportCompiled || strings.EqualFold(strings.TrimSpace(edition), "disabled")}
	complete := false
	defer func(owned *mcpBoot) {
		if !complete {
			owned.Close()
		}
	}(owner)
	owner.bus, err = events.NewBus(events.DefaultCapacity)
	if err != nil {
		return nil, err
	}
	owner.foundation, err = newMCPFoundation(ctx, mcpFoundationOptions{Store: store, Events: owner.bus, BootID: processBootID})
	if err != nil {
		return nil, err
	}
	dir, err := ownedStateDirectory(ctx, store)
	if err != nil {
		return nil, err
	}
	temporary := filepath.Join(dir, "mcp-launchers")
	// Legacy management needs real captured cleanup even when the caller has
	// not supplied a helper artifact. This does not activate a session service
	// or discover another executable from the desktop/PATH.
	owner.launchers = sessionmcp.NewLaunchers(sessionmcp.LauncherOptions{
		TempDir: temporary, LookupEnv: capturedMCPLookup(options.Environment, home),
		Executable: func() (string, error) { return "", errors.New("session MCP helper is not configured") },
	})
	if options.MCPToolsBinary != "" {
		if !filepath.IsAbs(options.MCPToolsBinary) {
			return nil, errors.New("MCP tools binary must be an explicit trusted absolute ottod path")
		}
		// Preserve the existing validation-only refusal before even creating
		// this composition's launcher directory in a copied profile.
		if err = refuseValidationOnly(dir); err != nil {
			return nil, err
		}
		// Credential/config files belong to this private profile. They are not
		// removed on shutdown: source held processes keep their handoff credentials.
		if err = os.MkdirAll(temporary, 0700); err != nil {
			return nil, err
		}
		owner.sessionMCP, err = composeMCPSession(ctx, store, tokens, options.Secrets, mcpSessionOptions{Home: home, BaseURL: options.apiOrigin, ToolsBinary: options.MCPToolsBinary, TempDir: temporary, Environment: options.Environment, DisableInstalledMCP: owner.installedDisabled})
		if err != nil {
			return nil, err
		}
		owner.options.sessionMCP = owner.sessionMCP
		owner.launchers = owner.sessionMCP.Launchers()
	}
	owner.sockets, err = mountEventsOn(router, store, tokens, owner.bus, owner.foundation.bridge)
	if err != nil {
		return nil, err
	}
	complete = true
	return owner, nil
}

// Close is the root closeEvents chain, including startup-failure rollback. It
// must follow manager join; it fences/joins session work and scoped callbacks
// before closing the one owned event bus/socket. Borrowed Store/Auth stay open.
func (o *mcpBoot) Close() {
	if o == nil {
		return
	}
	o.once.Do(func() {
		if o.sessionMCP != nil {
			o.sessionMCP.Close()
		}
		if o.foundation != nil {
			o.foundation.Close()
		}
		if o.bus != nil {
			o.bus.Close()
		}
		if o.sockets != nil {
			o.sockets.Close()
		}
	})
}
