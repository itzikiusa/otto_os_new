package apiclient

import (
	"context"
	"errors"
	"fmt"

	"otto/internal/connectionaccess"
	"otto/internal/connectionsrepo"
	"otto/internal/sshplan"
	"otto/internal/state"
)

// Resolve authority on every admission, before cache reuse. The source host
// authorizes shell and then reloads the connection; cached SSH is not cached
// permission and does not substitute the original actor's current authority.
func resolveSSHTunnelConfig(ctx context.Context, store *state.Store, authority *connectionaccess.Service, workspace, id, actor string) (sshplan.TunnelConfig, error) {
	if authority == nil || !authority.UsesStore(store) {
		return sshplan.TunnelConfig{}, errors.New("API SSH connection authority requires the same Store")
	}
	if err := authority.AuthorizeByID(ctx, id, actor, "shell"); err != nil {
		return sshplan.TunnelConfig{}, err
	}
	conn, err := connectionsrepo.New(store).Get(ctx, id)
	if err != nil {
		return sshplan.TunnelConfig{}, errors.New("SSH tunnel connection not found")
	}
	if conn.Kind != connectionsrepo.SSH {
		return sshplan.TunnelConfig{}, fmt.Errorf("connection '%s' is not an SSH connection", conn.Name)
	}
	if conn.WorkspaceID != nil && *conn.WorkspaceID != workspace {
		return sshplan.TunnelConfig{}, errors.New("SSH tunnel connection belongs to another workspace")
	}
	return sshConfigFromConnection(conn)
}
