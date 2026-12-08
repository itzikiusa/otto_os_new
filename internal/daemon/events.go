package daemon

import (
	"context"
	"errors"

	"github.com/gin-gonic/gin"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/mcp/uibridge"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/websocket"
)

// Source transport::boot_id is one ULID for the process, never per connection.
var processBootID = core.NewID()

type sessionOwners struct{ repo *sessionsrepo.Repo }

func (s sessionOwners) SessionOwner(ctx context.Context, id string) (*string, error) {
	session, e := s.repo.Get(ctx, id)
	if e != nil {
		return nil, e
	}
	owner := session.CreatedBy
	return &owner, nil
}
func mountEvents(router *gin.Engine, store *state.Store, tokens *auth.Repo) (*events.Bus, *websocket.Events, error) {
	bus, e := events.NewBus(events.DefaultCapacity)
	if e != nil {
		return nil, nil, e
	}
	sockets, e := mountEventsOn(router, store, tokens, bus, nil)
	if e != nil {
		bus.Close()
		return nil, nil, e
	}
	return bus, sockets, nil
}

// mountEventsOn borrows the supplied bus/bridge. Both the legacy entry point
// and MCP boot use this one route/transport constructor, with exactly one owner.
func mountEventsOn(router *gin.Engine, store *state.Store, tokens *auth.Repo, bus *events.Bus, bridge *uibridge.Bridge) (*websocket.Events, error) {
	if router == nil || store == nil || tokens == nil || bus == nil {
		return nil, errors.New("events mount requires actual router, state, auth and bus")
	}
	sockets, e := websocket.NewEvents(websocket.EventsConfig{Authenticator: tokens, Roles: access.NewRoleChecker(store), Owners: sessionOwners{sessionsrepo.New(store)}, Bus: bus, BootID: processBootID, UIBridge: bridge})
	if e != nil {
		return nil, e
	}
	router.GET("/ws/events", gin.WrapH(sockets))
	// Axum get also routes HEAD to its upgrade extractor, which returns405.
	router.HEAD("/ws/events", gin.WrapH(sockets))
	return sockets, nil
}
