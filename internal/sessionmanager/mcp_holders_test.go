//go:build (darwin || linux) && cgo

package sessionmanager

import (
	"context"
	"testing"

	"otto/internal/pty"
	"otto/internal/sessionmodel"
)

func TestMCPHeldHandoffKeepsCredentialAndNewServiceDurablyRevokes(t *testing.T) {
	m, r, _, ws := fixture(t)
	a := enableMCPFixture(t, m)
	cfg := managerHolderConfig(t)
	m.options.Holders = &cfg
	provider := "claude"
	row, e := m.Create(context.Background(), ws, "owner", CreateRequest{Kind: sessionmodel.Agent, Provider: &provider}, mcpShellSpec(ws))
	if e != nil {
		t.Fatal(e)
	}
	old := m.LiveHandle(row.ID)
	if old == nil || old.Holder() == nil {
		t.Fatal("fixture did not actually launch holder")
	}
	socket := old.HolderSocket()
	t.Cleanup(func() { _ = pty.TerminateHolder(socket); _ = old.Close() })
	raw := mcpChildToken(t, m, row.ID)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	killed, kept, e := m.ShutdownForRestart(ctx)
	if e != nil || killed != 0 || kept != 1 {
		t.Fatal(killed, kept, e)
	}
	m.options.MCP.Close() // Old volatile token index disappears; held credential survives.
	if _, e = a.Authenticate(context.Background(), raw); e != nil {
		t.Fatal("handoff revoked running child's credential", e)
	}
	next := New(r, m.events, m.providers, m.options)
	nextAuth := enableMCPFixture(t, next)
	summary, e := next.RestoreAll(context.Background())
	if e != nil || summary.KeptRunning != 1 {
		t.Fatal(summary, e)
	}
	if _, e = nextAuth.Authenticate(context.Background(), raw); e != nil {
		t.Fatal("boot sweep revoked adopted child's credential", e)
	}
	current := next.LiveHandle(row.ID)
	if current == nil || current.PID() != old.PID() {
		t.Fatal("handoff replaced real process")
	}
	if e = next.KillSession(context.Background(), row.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = nextAuth.Authenticate(context.Background(), raw); e == nil {
		t.Fatal("new service failed durable cleanup without volatile index")
	}
}
