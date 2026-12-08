package sessionshttp

import (
	"context"

	"otto/internal/auth"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
)

// Session detail can read persisted state and observe an admitted session. It
// has no capability to delegate metadata, resume a process, or attach a viewer.
type sessionDetailReader struct {
	load      func(context.Context, string) (sessionmodel.Session, error)
	authorize func(context.Context, auth.Context, sessionmodel.Session) error
	observe   func(context.Context, string) sessionmanager.ViewState
}

func (d sessionDetailReader) read(ctx context.Context, actor auth.Context, id string) (SessionOut, error) {
	row, err := d.load(ctx, id)
	if err != nil {
		return SessionOut{}, err
	}
	if err := d.authorize(ctx, actor, row); err != nil {
		return SessionOut{}, err
	}
	view := d.observe(ctx, row.ID)
	return SessionOut{Session: row, Live: view.Live, Viewers: view.Viewers, Held: view.Held}, nil
}
