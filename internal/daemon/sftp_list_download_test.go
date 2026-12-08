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

func TestIntegratedConnectorsWailsSFTPListDownloadAndOwnerCredentialsProof(t *testing.T) {
	const specialName = "report * שלום.txt"
	const payload = "synthetic-sftp-download-bytes-2026\n"

	home := t.TempDir()
	downloadDir := filepath.Join(home, "downloads")
	if err := os.MkdirAll(downloadDir, 0700); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var calls []sftpruntime.Command
	var controlPaths []string
	runner := &sftpAppRunner{
		fn: func(_ context.Context, c sftpruntime.Command) (sftpruntime.Output, error) {
			mu.Lock()
			calls = append(calls, c)
			for _, arg := range c.Args {
				if strings.HasPrefix(arg, "ControlPath=") {
					controlPaths = append(controlPaths, arg)
				}
			}
			mu.Unlock()
			in := string(c.Input)
			switch {
			case in == "pwd\n":
				return sftpruntime.Output{Stdout: []byte("Remote working directory: /srv/exports\n")}, nil
			case strings.Contains(in, "ls -la"):
				listing := "drwxr-xr-x 2 ops ops 4096 Jan 2 12:00 .\n" +
					"-rw-r--r-- 1 ops ops 35 Jan 2 12:00 " + specialName + "\n" +
					"-rw-r--r-- 1 ops ops 12 Jan 2 12:00 readme.md\n"
				return sftpruntime.Output{Stdout: []byte(listing)}, nil
			case strings.HasPrefix(in, "get "):
				// sftpruntime.Session.Download emits: get -- '<remote>' '<local>'\n
				expectedLocal := filepath.Join(downloadDir, specialName)
				if err := os.WriteFile(expectedLocal, []byte(payload), 0600); err != nil {
					return sftpruntime.Output{}, err
				}
				return sftpruntime.Output{Stdout: []byte("Fetching " + specialName + "\n")}, nil
			default:
				return sftpruntime.Output{}, nil
			}
		},
	}

	pool := sftpruntime.NewPool(sftpruntime.PoolOptions{
		Session: sftpruntime.Options{TempDir: t.TempDir(), Runner: runner, Lifecycle: context.Background()},
	})
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Home = func() (string, bool) { return home, true }
		o.Secrets = secrets.NewFileStore(t.TempDir())
		o.SFTPPool = pool
	})
	handler := f.app.handler
	ctx := context.Background()

	root, rootToken := seedAccount(t, f, "sftp-owner", true)
	viewer, viewerToken := seedAccount(t, f, "sftp-viewer", false)
	if err := access.NewGrantsRepo(f.store).SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.Connections, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	ws, err := workspaces.New(f.store).Create(ctx, "Connectors SFTP", t.TempDir(), root.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := workspaces.New(f.store).SetMember(ctx, ws.ID, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}

	// Create saved SSH profile through the mounted connections HTTP route.
	createBody := `{"name":"Saved SFTP Host","kind":"ssh","params":{"host":"files.fixture.invalid","port":2222,"user":"ops"}}`
	w := call(t, handler, "POST", "/api/v1/workspaces/"+ws.ID+"/connections", createBody, rootToken, nil)
	status(t, w, 200)
	var saved connectionsrepo.Connection
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
		t.Fatal(err, w.Body.String())
	}
	base := "/api/v1/connections/" + saved.ID + "/sftp/"

	// Anonymous and unauthorized viewers reach zero SFTP commands. Host-path downloads require root.
	status(t, call(t, handler, "GET", base+"list", "", "", nil), 401)
	status(t, call(t, handler, "GET", base+"list", "", viewerToken, nil), 404)
	deniedDownload := call(t, handler, "POST", base+"download", `{"remote_path":"/srv/exports/readme.md","local_path":"~/downloads"}`, viewerToken, nil)
	status(t, deniedDownload, 403)
	if !strings.Contains(deniedDownload.Body.String(), "Only the root user can read or write files") {
		t.Fatalf("host download missed the root-only path guard: %s", deniedDownload.Body.String())
	}
	if runner.count() != 0 {
		t.Fatalf("unauthorized SFTP callers reached transport: calls=%d", runner.count())
	}

	// Owner directory list preserves exact spaces, wildcard, and mixed-direction Unicode filename.
	w = call(t, handler, "GET", base+"list", "", rootToken, nil)
	status(t, w, 200)
	var listed struct {
		Path    string `json:"path"`
		Entries []struct {
			Name string `json:"name"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listed); err != nil {
		t.Fatal(err, w.Body.String())
	}
	foundSpecial := false
	for _, entry := range listed.Entries {
		if entry.Name == specialName {
			foundSpecial = true
		}
	}
	if listed.Path != "/srv/exports" || !foundSpecial {
		t.Fatalf("SFTP listing lost exact filename %q: %+v raw=%s", specialName, listed, w.Body.String())
	}

	// Owner download into ~/downloads resolves exact filename and preserves downloaded bytes.
	dlReq, _ := json.Marshal(map[string]string{
		"remote_path": "/srv/exports/" + specialName,
		"local_path":  "~/downloads",
	})
	w = call(t, handler, "POST", base+"download", string(dlReq), rootToken, nil)
	status(t, w, 200)
	var dlResp struct {
		LocalPath string `json:"local_path"`
		Bytes     uint64 `json:"bytes"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &dlResp); err != nil {
		t.Fatal(err, w.Body.String())
	}
	wantPath := filepath.Join(downloadDir, specialName)
	if dlResp.LocalPath != wantPath || dlResp.Bytes != uint64(len(payload)) {
		t.Fatalf("unexpected SFTP download result: %+v wantPath=%q wantBytes=%d", dlResp, wantPath, len(payload))
	}
	gotBytes, err := os.ReadFile(wantPath)
	if err != nil || string(gotBytes) != payload {
		t.Fatalf("downloaded file bytes mismatch: err=%v got=%q", err, string(gotBytes))
	}

	// Owner-scoped SFTP pool reuses one control socket for owner and passes saved profile user/port/host.
	mu.Lock()
	defer mu.Unlock()
	if len(calls) < 3 || len(controlPaths) < 3 {
		t.Fatalf("expected pwd+ls+get calls, got %d", len(calls))
	}
	firstCtl := controlPaths[0]
	for _, ctl := range controlPaths[1:] {
		if ctl != firstCtl {
			t.Fatalf("owner SFTP calls did not reuse owner-scoped session control socket: %v", controlPaths)
		}
	}
	joinedArgs := strings.Join(calls[0].Args, " ")
	if !strings.Contains(joinedArgs, "-P 2222") || !strings.Contains(joinedArgs, "ops@files.fixture.invalid") {
		t.Fatalf("SFTP transport missing saved SSH profile args: %s", joinedArgs)
	}
}
