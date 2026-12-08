//go:build (darwin || linux) && cgo

package daemon

import (
	"context"
	"net/http"
	"otto/internal/access"
	"otto/internal/auth"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestServerNativeAcceptedPacketRechecksActualCurrentAuthority(t *testing.T) {
	for _, change := range []string{"grant-revoked", "credential-revoked"} {
		t.Run(change, func(t *testing.T) {
			f, token, ws, row, audit := serverBridgeFixture(t, true)
			ctx := context.Background()
			actor, e := auth.New(f.store).Authenticate(ctx, token)
			if e != nil {
				t.Fatal(e)
			}
			entered, release := make(chan struct{}), make(chan struct{})
			var released sync.Once
			unblock := func() { released.Do(func() { close(release) }) }
			defer unblock()
			originalResolve := f.app.agentPackets.resolve
			var resolves atomic.Int32
			f.app.agentPackets.resolve = func(r *http.Request) (auth.Context, error) {
				if resolves.Add(1) == 2 {
					close(entered)
					select {
					case <-release:
					case <-r.Context().Done():
						return auth.Context{}, r.Context().Err()
					}
				}
				return originalResolve(r)
			}
			path := "/api/v1/workspaces/" + ws + "/agents/" + row.ID + "/context-packet/send"
			status(t, call(t, f.app.handler, "POST", path, `{"kind":"api","payload":{"answer":"not authorized at send time"}}`, token, nil), 200)
			// Observe the actual checked native reauthorization, then let its original resolver
			// run after the supported revocation. No fabricated auth context or Manager.
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("accepted native send never reached its real current-authority recheck")
			}
			if change == "grant-revoked" {
				e = f.app.grants.SetGrants(ctx, actor.EffectiveUser.ID, []access.Grant{})
			} else {
				e = auth.New(f.store).Revoke(ctx, token)
			}
			if e != nil {
				t.Fatal(e)
			}
			unblock()
			f.app.agentPackets.jobs.Wait()
			if len(serverBridgeRequests(t, audit)) != 1 {
				t.Fatal("accepted native packet ignored current source authority at actual typed send")
			}
		})
	}
}
