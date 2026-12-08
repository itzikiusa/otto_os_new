package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
)

// The mounted launcher must use the source OS-temp allowance, independently
// of the profile temp folder and workspace. Closing the actual Runtime first
// gives a deterministic admission marker without any provider or file job.
func TestIntegratedProductSystemTempCWDReachesActualRuntimeAdmission(t *testing.T) {
	f, token, ws := productMountedFixture(t)
	draft := productMountedDraft(t, f, token, ws)
	cwd, err := os.MkdirTemp(os.TempDir(), "otto-product-cwd-private-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Remove(cwd); err != nil {
			t.Error(err)
		}
	})
	if err := f.app.product.runtime.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(map[string]string{"cwd": cwd, "provider": "not-configured-private-provider"})
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/workspaces/" + ws + "/product/stories/" + draft.Story.ID + "/rewrite"
	response := call(t, f.app.handler, http.MethodPost, path, string(body), token, nil)
	if strings.Contains(response.Body.String(), "must be inside the workspace folder or a git checkout") {
		t.Fatalf("source OS-temp CWD rejected before actual runtime admission: %d %s", response.Code, response.Body.String())
	}
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "product service is closing") {
		t.Fatalf("did not reach the actual closed-runtime refusal: %d %s", response.Code, response.Body.String())
	}
}
