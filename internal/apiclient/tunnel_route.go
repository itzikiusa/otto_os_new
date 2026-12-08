package apiclient

import (
	"context"
	"errors"
)

func (e *Executor) acquireTunnel(ctx context.Context, workspace, actor string, id *string) (context.Context, string, func(), error) {
	if id == nil {
		return ctx, "", func() {}, nil
	}
	if e.tunnels == nil {
		return nil, "", nil, errors.New("SSH tunnel provider is not configured")
	}
	lease, err := e.tunnels.Acquire(ctx, workspace, *id, actor)
	if err != nil {
		return nil, "", nil, err
	}
	return lease.Context(), lease.ProxyURL(), lease.Release, nil
}
