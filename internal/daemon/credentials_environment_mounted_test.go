package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/connectionsrepo"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
	"strings"
	"testing"
)

func TestCapturedFileCredentialsActualApplication(t *testing.T) {
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Secrets = nil
		o.Environment = []string{"OTTO_SECRETS=file", "OTTO_SECRETS_ALLOW_PLAINTEXT=1"}
	})
	if f.app.share == nil || f.app.share.control == nil {
		t.Fatal("actual app did not retain managed credentials")
	}
	if got := f.app.share.control.Status().Mode; got != secrets.Plaintext {
		t.Fatalf("captured explicit file selection ignored: %v", got)
	}
	// The mode assertion runs before any secret operation, so the regression
	// fails without ever requesting a native Keychain read/write.
	user, token := seedAccount(t, f, "private-file-mode-root", true)
	ws, err := workspaces.New(f.store).Create(context.Background(), "Private file mode", t.TempDir(), user.ID)
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/workspaces/" + ws.ID + "/connections"
	body := `{"name":"Private fixture Redis","kind":"redis","params":{"host":"127.0.0.1","port":6379},"secret":"private-captured-env-value"}`
	status(t, call(t, f.app.handler, "POST", path, body, "", nil), 401)
	response := call(t, f.app.handler, "POST", path, body, token, nil)
	status(t, response, 200)
	if strings.Contains(response.Body.String(), "private-captured-env-value") {
		t.Fatal("connection response disclosed secret")
	}
	var connection connectionsrepo.Connection
	if err = json.Unmarshal(response.Body.Bytes(), &connection); err != nil || connection.SecretRef == nil {
		t.Fatal("missing opaque saved secret", err)
	}
	value, found, err := f.app.automation.secrets.Get(*connection.SecretRef)
	if err != nil || !found || value != "private-captured-env-value" {
		t.Fatal("actual saved secret did not round-trip", found, err)
	}
	if _, found, err = f.app.automation.secrets.Get("private-absent-fixture-key"); err != nil || found {
		t.Fatal("file miss consulted legacy Keychain", found, err)
	}

}
