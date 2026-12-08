package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"otto/internal/access"
	"otto/internal/connectionsrepo"
	"otto/internal/secrets"
	"otto/internal/sftpruntime"
	"otto/internal/state"
	"otto/internal/workspaces"
)

// TestIntegratedConnectorsSFTPReopenGrantEnforcementAndNoProfileLeak proves:
//  1. Saved SSH/SFTP connections reopen with durable ID/params and never leak raw secrets
//     or touch the real user's $HOME/.ssh profile (ControlPath strictly stays inside isolated TempDir).
//  2. SFTP listing preserves CRLF-stripped symlink targets alongside regular files with " -> ".
//  3. Granular grants enforce sftp_read vs sftp_write (read-only viewer lists using its own
//     isolated control socket, fails closed 403 on mkdir/remove with 0 mutating commands),
//     and live policy revocation immediately denies follow-up reopen/list with 0 transport calls.
func TestIntegratedConnectorsSFTPReopenGrantEnforcementAndNoProfileLeak(t *testing.T) {
	t.Parallel()
	const secretPass = "sftp-super-secret-passphrase-279"

	isolatedHome := t.TempDir()
	isolatedRuntimeTemp := t.TempDir()
	realHome, _ := os.UserHomeDir()

	var mu sync.Mutex
	var mutatingCmds int
	var controlPaths []string

	runner := &sftpAppRunner{
		fn: func(_ context.Context, c sftpruntime.Command) (sftpruntime.Output, error) {
			mu.Lock()
			for _, arg := range c.Args {
				if strings.HasPrefix(arg, "ControlPath=") {
					controlPaths = append(controlPaths, strings.TrimPrefix(arg, "ControlPath="))
				}
			}
			in := string(c.Input)
			if strings.HasPrefix(in, "mkdir ") || strings.HasPrefix(in, "rm ") || strings.HasPrefix(in, "rmdir ") {
				mutatingCmds++
			}
			mu.Unlock()
			switch {
			case in == "pwd\n":
				return sftpruntime.Output{Stdout: []byte("Remote working directory: /srv/exports\n")}, nil
			case strings.Contains(in, "ls -la"):
				listing := "drwxr-xr-x 2 ops ops 4096 Jun 20 12:00 .\r\n" +
					"-rw-r--r-- 1 ops ops 12 Jun 20 12:00 backup -> old\r\n" +
					"lrwxr-xr-x 1 ops ops 10 Jun 20 12:00 current -> release-42\r\n"
				return sftpruntime.Output{Stdout: []byte(listing)}, nil
			default:
				return sftpruntime.Output{}, nil
			}
		},
	}

	pool := sftpruntime.NewPool(sftpruntime.PoolOptions{
		Session: sftpruntime.Options{TempDir: isolatedRuntimeTemp, Runner: runner, Lifecycle: context.Background()},
	})
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Home = func() (string, bool) { return isolatedHome, true }
		o.Secrets = secrets.NewFileStore(t.TempDir())
		o.SFTPPool = pool
	})
	handler := f.app.handler
	ctx := context.Background()

	root, rootToken := seedAccount(t, f, "sftp279-root", true)
	viewer, viewerToken := seedAccount(t, f, "sftp279-viewer", false)
	if err := access.NewGrantsRepo(f.store).SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.Connections, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	ws, err := workspaces.New(f.store).Create(ctx, "SSH SFTP Grants Isolation", t.TempDir(), root.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := workspaces.New(f.store).SetMember(ctx, ws.ID, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}

	// Create saved SSH/SFTP profile with secret; secret must NEVER leak in HTTP JSON.
	createBody := `{"name":"Isolated SFTP Server","kind":"ssh","params":{"host":"sftp.fixture.invalid","port":2222,"user":"deploy"},"secret":"` + secretPass + `"}`
	wCreate := call(t, handler, "POST", "/api/v1/workspaces/"+ws.ID+"/connections", createBody, rootToken, nil)
	status(t, wCreate, 200)
	if strings.Contains(wCreate.Body.String(), secretPass) {
		t.Fatalf("saved SSH connection response leaked raw secret")
	}
	var saved connectionsrepo.Connection
	if err := json.Unmarshal(wCreate.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/connections/" + saved.ID + "/sftp/"

	// 1. Viewer with no resource grant fails closed before touching SFTP transport.
	status(t, call(t, handler, "GET", base+"list", "", viewerToken, nil), 404)
	if runner.count() != 0 {
		t.Fatalf("ungranted viewer reached SFTP transport: calls=%d", runner.count())
	}

	// 2. Owner list verifies CRLF stripping + symlink target extraction + regular arrow preservation.
	wRootList := call(t, handler, "GET", base+"list", "", rootToken, nil)
	status(t, wRootList, 200)
	if strings.Contains(wRootList.Body.String(), secretPass) {
		t.Fatalf("SFTP list response leaked raw secret")
	}
	var listed struct {
		Path    string `json:"path"`
		Entries []struct {
			Name          string  `json:"name"`
			Kind          string  `json:"kind"`
			SymlinkTarget *string `json:"symlink_target"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(wRootList.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	var sawArrowFile, sawSymlink bool
	for _, e := range listed.Entries {
		if e.Name == "backup -> old" && e.Kind == "file" && e.SymlinkTarget == nil {
			sawArrowFile = true
		}
		if e.Name == "current" && e.Kind == "symlink" && e.SymlinkTarget != nil && *e.SymlinkTarget == "release-42" {
			sawSymlink = true
		}
	}
	if !sawArrowFile || !sawSymlink {
		t.Fatalf("CRLF/symlink parsing mismatch on SFTP list: %s", wRootList.Body.String())
	}

	// 3. Reopen saved connection via workspace list: durable ID preserved, raw secret absent.
	wReopen := call(t, handler, "GET", "/api/v1/workspaces/"+ws.ID+"/connections", "", rootToken, nil)
	status(t, wReopen, 200)
	if strings.Contains(wReopen.Body.String(), secretPass) {
		t.Fatalf("workspace connections reopen leaked raw secret")
	}
	var conns []connectionsrepo.Connection
	if err := json.Unmarshal(wReopen.Body.Bytes(), &conns); err != nil {
		t.Fatal(err)
	}
	foundSaved := false
	for _, c := range conns {
		if c.ID == saved.ID && c.Kind == "ssh" {
			foundSaved = true
		}
	}
	if !foundSaved {
		t.Fatalf("reopen listing lost saved SSH/SFTP connection %q", saved.ID)
	}

	// 4. Grant viewer discover + sftp_read ONLY (no sftp_write).
	repo := access.NewResourceAccessRepo(f.store)
	pol, err := repo.GetPolicy(ctx, access.Connection, saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	pol.Rules = append(pol.Rules,
		access.AccessRule{ID: "sftp279-read", SubjectKind: access.SubjectUser, SubjectID: viewer.ID, Effect: access.Allow, Operations: []string{"discover", "sftp_read"}},
	)
	if _, err := repo.PutPolicy(ctx, pol, pol.Revision, access.AccessActor{RealUserID: root.ID}); err != nil {
		t.Fatal(err)
	}

	// Viewer browse succeeds on reopened path; mutating mkdir/remove fail closed with 403 and 0 mutating commands.
	status(t, call(t, handler, "GET", base+"list?path=/srv/exports/sub", "", viewerToken, nil), 200)
	status(t, call(t, handler, "POST", base+"mkdir", `{"path":"/srv/exports/denied"}`, viewerToken, nil), 403)
	status(t, call(t, handler, "POST", base+"remove", `{"path":"/srv/exports/readme.md"}`, viewerToken, nil), 403)

	mu.Lock()
	if mutatingCmds != 0 {
		mu.Unlock()
		t.Fatalf("read-only viewer triggered %d mutating SFTP commands", mutatingCmds)
	}
	// Verify ControlPaths stay strictly inside isolatedRuntimeTemp (no real user profile leak)
	// and viewer did NOT share root's control socket!
	if len(controlPaths) < 3 {
		mu.Unlock()
		t.Fatalf("expected root + viewer control paths, got %v", controlPaths)
	}
	rootCtl := controlPaths[0]
	viewerCtl := controlPaths[len(controlPaths)-1]
	for _, ctl := range controlPaths {
		cleanCtl := filepath.Clean(ctl)
		if !strings.HasPrefix(cleanCtl, filepath.Clean(isolatedRuntimeTemp)+string(os.PathSeparator)) {
			mu.Unlock()
			t.Fatalf("SFTP ControlPath escaped isolated TempDir: %q not under %q", cleanCtl, isolatedRuntimeTemp)
		}
		if realHome != "" && strings.HasPrefix(cleanCtl, filepath.Join(realHome, ".ssh")) {
			mu.Unlock()
			t.Fatalf("SFTP ControlPath leaked into real user ~/.ssh: %q", cleanCtl)
		}
	}
	if viewerCtl == rootCtl {
		mu.Unlock()
		t.Fatalf("viewer reused root SFTP control socket: %q", viewerCtl)
	}
	mu.Unlock()

	// 5. Revoke viewer grant live -> subsequent SFTP list fails closed with 0 additional transport calls.
	pol2, err := repo.GetPolicy(ctx, access.Connection, saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	filtered := make([]access.AccessRule, 0, len(pol2.Rules))
	for _, r := range pol2.Rules {
		if r.ID != "sftp279-read" {
			filtered = append(filtered, r)
		}
	}
	pol2.Rules = filtered
	if _, err := repo.PutPolicy(ctx, pol2, pol2.Revision, access.AccessActor{RealUserID: root.ID}); err != nil {
		t.Fatal(err)
	}
	beforeRevokedCalls := runner.count()
	wRevoked := call(t, handler, "GET", base+"list", "", viewerToken, nil)
	if wRevoked.Code != 403 && wRevoked.Code != 404 {
		t.Fatalf("revoked viewer SFTP list expected 403/404, got %d: %s", wRevoked.Code, wRevoked.Body.String())
	}
	if runner.count() != beforeRevokedCalls {
		t.Fatalf("revoked viewer reached SFTP transport: before=%d after=%d", beforeRevokedCalls, runner.count())
	}
}
