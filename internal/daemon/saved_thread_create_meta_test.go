package daemon

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"otto/internal/auth"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func TestMountedThreadCreateAvailabilityRequiresFullAuth(t *testing.T) {
	t.Run("allow tokens", func(t *testing.T) {
		for _, allow := range []string{"GET,HEAD", "GET, HEAD", "GET,\tHEAD"} {
			if !stockThreadCreateAllowsReadMethods(allow) {
				t.Errorf("expected read methods for Allow %q", allow)
			}
		}
		for _, allow := range []string{"GET, HEAD, POST", "GET, GET", "HEAD, GET", "GET, HEAD, HEAD", "GET,,HEAD", "GET HEAD", "GET,\nHEAD"} {
			if stockThreadCreateAllowsReadMethods(allow) {
				t.Errorf("accepted invalid stock Allow %q", allow)
			}
		}
	})
	const key = "threads_create_available"
	for _, arm := range []struct {
		name     string
		injected bool
	}{
		{name: "stock"},
		{name: "injected", injected: true},
	} {
		t.Run(arm.name, func(t *testing.T) {
			ctx := context.Background()
			fake := &mountedThreadCreateProvider{}
			f := integrated(t, func(_ *state.Store, options *BootOptions) {
				options.Browser = privateBrowserAdapters(t)
				if arm.injected {
					options.SavedThreadProvider = fake
					options.SavedThreadStarter = fake
				}
			})
			handler := f.app.handler
			assertMeta := func(token string, onboarding bool, want any) {
				t.Helper()
				response := call(t, handler, http.MethodGet, "/api/v1/meta", "", token, nil)
				status(t, response, http.StatusOK)
				body := jsonBody(t, response)
				got, present := body[key]
				if body["needs_onboarding"] != onboarding || present != (want != nil) || got != want {
					t.Fatalf("meta availability = %v (present %t), onboarding = %v; want %v, %t",
						got, present, body["needs_onboarding"], want, onboarding)
				}
			}
			assertMeta("", true, nil)
			user, token := seedAccount(t, f, "create-meta-owner", true)
			assertMeta(token, false, arm.injected)
			assertMeta("", false, nil)
			assertMeta("invalid-fixture-bearer", false, nil)
			mcp, err := auth.New(f.store).IssueMCPToken(ctx, user.ID, nil)
			if err != nil {
				t.Fatal(err)
			}
			assertMeta(mcp, false, nil)

			workspace, err := workspaces.New(f.store).Create(ctx, "Private Create readiness", t.TempDir(), user.ID)
			if err != nil {
				t.Fatal(err)
			}
			path := "/api/v1/workspaces/" + workspace.ID + "/runtime-sessions"
			const rejected = `{"provider":"codex","plan":true}`
			response := call(t, handler, http.MethodPost, path, rejected, token, nil)
			if arm.injected {
				status(t, response, http.StatusConflict)
				if !strings.Contains(response.Body.String(), "plan is unavailable for installed Thread creation") {
					t.Fatalf("expected the mounted Create decoder, got %s", response.Body.String())
				}
				status(t, call(t, handler, http.MethodPost, path, rejected, "", nil), http.StatusUnauthorized)
			} else {
				status(t, response, http.StatusMethodNotAllowed)
				allow := strings.Join(response.Header().Values("Allow"), ",")
				if !stockThreadCreateAllowsReadMethods(allow) {
					t.Fatalf("stock workspace runtime methods = %q, want GET then HEAD", allow)
				}
			}
			if fake.creates.Load() != 0 || fake.resumes.Load() != 0 {
				t.Fatal("readiness or rejected Create entered the inert provider")
			}
		})
	}
}

func stockThreadCreateAllowsReadMethods(allow string) bool {
	methods := strings.Split(allow, ",")
	return len(methods) == 2 && strings.Trim(methods[0], " \t") == http.MethodGet &&
		strings.Trim(methods[1], " \t") == http.MethodHead
}
