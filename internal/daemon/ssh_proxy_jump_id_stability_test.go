package daemon

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"otto/internal/connectioncmd"
	"otto/internal/connectionsrepo"
	"otto/internal/secrets"
	"otto/internal/sshplan"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func TestIntegratedConnectorsSSHTerminalIDStableThroughProxyJumpPatchAndReopen(t *testing.T) {
	t.Parallel()
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Secrets = secrets.NewFileStore(t.TempDir())
	})
	handler := f.app.handler
	ctx := context.Background()

	root, rootToken := seedAccount(t, f, "ssh-id-root", true)
	ws, err := workspaces.New(f.store).Create(ctx, "SSH ProxyJump ID Stability", t.TempDir(), root.ID)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Create legacy saved SSH profile (no jump host yet).
	createBody := `{"name":"Legacy SSH Target","kind":"ssh","params":{"host":"target.fixture.internal","port":22,"user":"ops"}}`
	wCreate := call(t, handler, "POST", "/api/v1/workspaces/"+ws.ID+"/connections", createBody, rootToken, nil)
	status(t, wCreate, 200)
	var created connectionsrepo.Connection
	if err := json.Unmarshal(wCreate.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.ID == "" {
		t.Fatal("expected durable SSH connection ID")
	}

	// 2. PATCH the saved SSH profile to add jump host (isolated reconnect update).
	patchBody := `{"name":"Legacy SSH Target","kind":"ssh","params":{"host":"target.fixture.internal","port":22,"user":"ops","jump":"bastion.fixture.internal:2222"}}`
	wPatch := call(t, handler, "PATCH", "/api/v1/connections/"+created.ID, patchBody, rootToken, nil)
	status(t, wPatch, 200)
	var patched connectionsrepo.Connection
	if err := json.Unmarshal(wPatch.Body.Bytes(), &patched); err != nil {
		t.Fatal(err)
	}
	if patched.ID != created.ID {
		t.Fatalf("SSH connector ID changed across PATCH: before=%q after=%q", created.ID, patched.ID)
	}

	// 3. Reopen via workspace connection list and verify same durable ID + jump argv preservation.
	wList := call(t, handler, "GET", "/api/v1/workspaces/"+ws.ID+"/connections", "", rootToken, nil)
	status(t, wList, 200)
	var listed []connectionsrepo.Connection
	if err := json.Unmarshal(wList.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	var reopened *connectionsrepo.Connection
	for i := range listed {
		if listed[i].ID == created.ID {
			reopened = &listed[i]
			break
		}
	}
	if reopened == nil {
		t.Fatalf("reopened workspace list missing durable SSH connector ID %q", created.ID)
	}

	spec, _, err := connectioncmd.BuildCommand(*reopened, nil, sshplan.TerminalOptions{})
	if err != nil {
		t.Fatalf("BuildCommand(reopened SSH): %v", err)
	}
	joined := strings.Join(spec.Args, " ")
	if !strings.Contains(joined, "-J bastion.fixture.internal:2222") {
		t.Fatalf("reopened SSH argv missing -J jump host: %v", spec.Args)
	}
}
