package connectionshttp

import (
	"context"
	"encoding/json"

	"otto/internal/core"
	"otto/internal/identity"
)

// ExportedProfile is transient response preparation. It must never be logged or
// written to an export file by the host. The renderer removes opaque references.
// A nil Password means the caller did not opt in or the profile has no secret.
type ExportedProfile struct {
	Record   json.RawMessage
	Password *string
}

// ProfileExporter is supplied by the SAME saved-connection handler used for CRUD.
// A separate repository/secret-store wrapper would race credential rotation.
type ProfileExporter interface {
	ExportProfile(context.Context, string, string, bool) (ExportedProfile, error)
}

func (h *handler) ExportProfile(ctx context.Context, id, actorID string, includePasswords bool) (ExportedProfile, error) {
	h.credentials.Lock()
	defer h.credentials.Unlock()
	actor, e := identity.New(h.o.Repo.Pool()).Get(ctx, actorID)
	if e != nil {
		return ExportedProfile{}, e
	}
	if actor.Disabled || !actor.IsRoot {
		return ExportedProfile{}, forbidden("connection export requires an active root user")
	}
	connection, e := h.o.Repo.Get(ctx, id)
	if e != nil {
		return ExportedProfile{}, e
	}
	var password *string
	if includePasswords && connection.SecretRef != nil {
		value, exists, e := h.o.Secrets.Get(*connection.SecretRef)
		if e != nil {
			return ExportedProfile{}, internal("Could not read a saved connection credential; no export was produced")
		}
		if !exists {
			return ExportedProfile{}, core.Error{Kind: core.Conflict, Detail: "A saved connection credential is missing; reconnect it or export without passwords"}
		}
		password = &value
	}
	record, e := json.Marshal(connection)
	if e != nil {
		return ExportedProfile{}, internal("Could not serialize connection profile")
	}
	return ExportedProfile{record, password}, nil
}
