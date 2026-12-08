package daemon

import (
	"context"
	"otto/internal/state"
	"otto/internal/workspaces"
	"testing"
)

func TestApplicationMountsConcreteVault(t *testing.T) {
	home := t.TempDir()
	f := integrated(t, func(_ *state.Store, options *BootOptions) { options.Home = func() (string, bool) { return home, true } })
	user, token := seedAccount(t, f, "private-vault-mount-root", true)
	workspace, err := workspaces.New(f.store).Create(context.Background(), "Private Vault mount", t.TempDir(), user.ID)
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/workspaces/" + workspace.ID + "/vault/vaults"
	status(t, call(t, f.app.handler, "GET", path, "", "", nil), 401)
	response := call(t, f.app.handler, "GET", path, "", token, nil)
	status(t, response, 200)
	if response.Body.String() != "[]" {
		t.Fatal("fresh private vault registrations", response.Body.String())
	}
}
