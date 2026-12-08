package sshdriver

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/testwire"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

const (
	fixtureFirstCommand = "printf fixture-start"
	fixtureFirstOutput  = "SSH_FIXTURE_FIRST_COMMAND_RECEIVED"
	fixtureInput        = "printf fixture-input"
	fixtureInputOutput  = "SSH_FIXTURE_TERMINAL_INPUT_RECEIVED"
)

// Requires the candidate daemon, production Go worker, and catalog witness.go
// built for this machine. Every process, key, profile, and store is temporary.
func TestSavedSSHProfileThroughDaemon(t *testing.T) {
	daemon, worker, witness := os.Getenv("OTTO_TEST_SSH_DAEMON"), os.Getenv("OTTO_TEST_SSH_WORKER"), os.Getenv("OTTO_TEST_SSH_WITNESS")
	if daemon == "" && worker == "" && witness == "" {
		t.Skip("set OTTO_TEST_SSH_DAEMON, OTTO_TEST_SSH_WORKER, and OTTO_TEST_SSH_WITNESS to run the POSIX daemon fixture")
	}
	if !filepath.IsAbs(daemon) || !filepath.IsAbs(worker) || !filepath.IsAbs(witness) || runtime.GOOS == "windows" {
		t.Fatal("the daemon fixture requires three absolute executable paths on a POSIX system")
	}
	sshPath, err := exec.LookPath("ssh")
	if err != nil {
		t.Fatal(err)
	}
	lsof, err := exec.LookPath("lsof")
	if err != nil {
		t.Fatal("lsof is required to verify the fixture daemon owns its listener")
	}
	var baseline []map[string]any
	for _, mode := range []string{"built-in", "go-worker"} {
		t.Run(mode, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			fixture, connections := startHostSSHFixture(t, root)
			digest := func(path string) string { return fmt.Sprintf("%x", sha256.Sum256(sshFixtureRead(t, path))) }
			var pluginRoot, events string
			if mode == "go-worker" {
				pluginRoot, events = stageSSHFixtureWorker(t, root, worker, witness)
				t.Logf("worker sha256 %s, witness sha256 %s", digest(worker), digest(witness))
			}
			api := startSSHFixtureDaemon(t, root, daemon, lsof, sshPath, pluginRoot)
			profile := func(name, user string) string {
				row := api.require(t, "POST", "/workspaces/"+api.workspace+"/connections", map[string]any{
					"name": name, "kind": "ssh", "environment": "dev", "first_command": fixtureFirstCommand,
					"params": map[string]any{"host": "127.0.0.1", "port": fixture.Port(), "user": user,
						"identity_file": filepath.Join(root, "identity")},
				})
				return "/connections/" + row["id"].(string)
			}
			good := profile("SSH fixture", "fixture")
			bad := profile("SSH rejected fixture", "fixture-rejected")
			token := api.token
			api.token = ""
			if status, _ := api.request(t, "POST", good+"/test", nil); status != http.StatusUnauthorized {
				t.Fatalf("unauthenticated test returned HTTP %d", status)
			}
			api.token = token
			assertSSHFixtureEvents(t, events)
			accepted := api.require(t, "POST", good+"/test", nil)
			if accepted["ok"] != true || accepted["message"] != "ok" || accepted["latency_ms"] == nil || connections.Load() != 1 {
				t.Fatalf("saved profile did not authenticate exactly once: %+v, connections %d", accepted, connections.Load())
			}
			assertSSHFixtureEvents(t, events, "connectors.ssh.probe")
			rejected := api.require(t, "POST", bad+"/test", nil)
			if rejected["ok"] != false || !strings.Contains(fmt.Sprint(rejected["message"]), "Permission denied") ||
				rejected["hint"] == nil || rejected["latency_ms"] == nil || connections.Load() != 2 {
				t.Fatalf("SSH rejection changed or was retried: %+v, connections %d", rejected, connections.Load())
			}
			assertSSHFixtureEvents(t, events, "connectors.ssh.probe", "connectors.ssh.probe")
			_, connectionID, _ := strings.Cut(good, "/connections/")
			session := api.require(t, "POST", good+"/open", map[string]any{
				"workspace_id": api.workspace, "title": "SSH fixture terminal", "cwd": "fixture directory",
			})
			if session["connection_id"] != connectionID || session["title"] != "SSH fixture terminal" {
				t.Fatalf("wrong saved-profile session: %+v", session)
			}
			status, body := api.request(t, "GET", "/workspaces/"+api.workspace+"/connections", nil)
			var rows []map[string]any
			if status != http.StatusOK || json.Unmarshal(body, &rows) != nil {
				t.Fatalf("could not read saved-profile recency: HTTP %d, %s", status, body)
			}
			var recent bool
			for _, row := range rows {
				if row["id"] == connectionID && row["last_opened_at"] != nil {
					recent = true
				}
			}
			if !recent {
				t.Fatal("opening the terminal did not update saved-profile recency")
			}
			sessionPath := "/sessions/" + session["id"].(string)
			api.waitScreen(t, sessionPath, fixtureFirstOutput)
			assertSSHFixtureEvents(t, events, "connectors.ssh.probe", "connectors.ssh.probe", "connectors.ssh.plan")
			api.require(t, "POST", sessionPath+"/input", map[string]any{"text": fixtureInput})
			api.waitScreen(t, sessionPath, fixtureInputOutput)
			if connections.Load() != 3 {
				t.Fatalf("expected exactly one connection per test/open, got %d", connections.Load())
			}
			api.require(t, "POST", sessionPath+"/input", map[string]any{"text": "exit"})
			assertSSHFixtureEvents(t, events, "connectors.ssh.probe", "connectors.ssh.probe", "connectors.ssh.plan")
			delete(accepted, "latency_ms")
			delete(rejected, "latency_ms")
			outcomes := []map[string]any{accepted, rejected}
			if mode == "built-in" {
				baseline = outcomes
			} else if !reflect.DeepEqual(outcomes, baseline) {
				t.Fatalf("saved-profile probe payload differs from built-in: %+v, expected %+v", outcomes, baseline)
			}
			t.Logf("3 SSH handshakes, unauthorized request denied, exact probe results, saved-profile recency, remote PTY first command and input confirmed")
			if events != "" {
				t.Log("verified worker replies, in HTTP request order: probe, probe, plan")
			}
		})
	}
}

func startHostSSHFixture(t *testing.T, root string) (*testwire.Server, *atomic.Uint32) {
	t.Helper()
	key, client := testSSHKey(t)
	_, host := testSSHKey(t)
	config := &ssh.ServerConfig{PublicKeyCallback: func(meta ssh.ConnMetadata, got ssh.PublicKey) (*ssh.Permissions, error) {
		if meta.User() != "fixture" || !bytes.Equal(got.Marshal(), client.PublicKey().Marshal()) {
			return nil, fmt.Errorf("fixture rejects this identity")
		}
		return &ssh.Permissions{}, nil
	}}
	config.AddHostKey(host)
	var connections atomic.Uint32
	server := testwire.Listen(t, func(conn net.Conn) {
		connections.Add(1)
		peer, channels, requests, err := ssh.NewServerConn(conn, config)
		if err != nil {
			return // Rejected profile exercises this authentication failure.
		}
		defer peer.Close()
		go ssh.DiscardRequests(requests)
		incoming, ok := <-channels
		if !ok || incoming.ChannelType() != "session" {
			return
		}
		channel, session, err := incoming.Accept()
		if err != nil {
			return
		}
		defer channel.Close()
		serveSSHFixtureSession(channel, session)
	})
	private, err := ssh.MarshalPrivateKey(key, "daemon SSH fixture")
	if err != nil {
		t.Fatal(err)
	}
	sshFixtureWrite(t, filepath.Join(root, "identity"), pem.EncodeToMemory(private), 0600)
	sshFixtureWrite(t, filepath.Join(root, "known_hosts"), []byte(knownhosts.Line([]string{server.Address()}, host.PublicKey())+"\n"), 0600)
	return server, &connections
}

func serveSSHFixtureSession(channel ssh.Channel, session <-chan *ssh.Request) {
	pty := false
	for request := range session {
		switch request.Type {
		case "pty-req":
			pty = true
			_ = request.Reply(true, nil)
		case "exec":
			var payload struct{ Command string }
			if ssh.Unmarshal(request.Payload, &payload) != nil || payload.Command != "exit" {
				_ = request.Reply(false, nil)
				return
			}
			_ = request.Reply(true, nil)
			_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{}))
			return
		case "shell":
			_ = request.Reply(pty, nil)
			if !pty {
				return
			}
			go ssh.DiscardRequests(session)
			commands := bufio.NewScanner(channel)
			for commands.Scan() {
				switch strings.TrimSpace(commands.Text()) {
				case "cd 'fixture directory' && " + fixtureFirstCommand:
					fmt.Fprint(channel, fixtureFirstOutput+"\r\n")
				case fixtureInput:
					fmt.Fprint(channel, fixtureInputOutput+"\r\n")
				case "exit":
					_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{}))
					return
				}
			}
			return
		default:
			_ = request.Reply(false, nil)
		}
	}
}

func stageSSHFixtureWorker(t *testing.T, root, worker, witness string) (string, string) {
	t.Helper()
	plugins, events := filepath.Join(root, "staged"), filepath.Join(root, "worker.jsonl")
	const version = "v0.0.0"
	asset := fmt.Sprintf("otto-plugin-connectors-%s-%s", runtime.GOOS, runtime.GOARCH)
	directory := filepath.Join(plugins, "connectors", "versions", version)
	if err := os.MkdirAll(filepath.Join(directory, "ui"), 0700); err != nil {
		t.Fatal(err)
	}
	hash := func(data []byte) string { d := sha256.Sum256(data); return hex.EncodeToString(d[:]) }
	writeJSON := func(path string, value any) string {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		sshFixtureWrite(t, path, data, 0600)
		return hash(data)
	}
	launcher := sshFixtureRead(t, witness)
	workerDigest := hash(launcher)
	sshFixtureWrite(t, filepath.Join(directory, asset), launcher, 0700)
	sshFixtureWrite(t, events, nil, 0600)
	writeJSON(filepath.Join(directory, "witness.json"), map[string]any{"worker": worker, "events": events, "slug": "connectors"})
	const manifestName, ui = "otto-plugin.json", "ui/manifest.json"
	uiDigest := writeJSON(filepath.Join(directory, ui), map[string]any{})
	manifestDigest := writeJSON(filepath.Join(directory, manifestName), map[string]any{
		"schema": 1, "plugin": "connectors", "version": version, "os": runtime.GOOS, "arch": runtime.GOARCH,
		"host_abi": 1, "worker_protocol": 1, "executable": map[string]string{"file": asset, "sha256": workerDigest},
		"ui": map[string]string{"manifest": ui, "sha256": uiDigest}, "tools": []string{},
	})
	writeJSON(filepath.Join(plugins, "connectors", "active.json"), map[string]any{
		"version": version, "asset": asset, "sha256": workerDigest,
		"package": map[string]string{"manifest": manifestName, "sha256": manifestDigest, "archive_sha256": manifestDigest},
	})
	return plugins, events
}

type sshFixtureDaemon struct{ base, token, workspace string }

func startSSHFixtureDaemon(t *testing.T, root, daemon, lsof, sshPath, plugins string) *sshFixtureDaemon {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	port := fmt.Sprint(listener.Addr().(*net.TCPAddr).Port)
	listener.Close()
	for _, sub := range []string{"home", "tmp", "bin", "workspace"} {
		if err := os.Mkdir(filepath.Join(root, sub), 0700); err != nil {
			t.Fatal(err)
		}
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
	launcher := "#!/bin/sh\nexec " + quote(sshPath) + " -F /dev/null -o GlobalKnownHostsFile=/dev/null -o " +
		quote("UserKnownHostsFile="+filepath.Join(root, "known_hosts")) + " \"$@\"\n"
	sshFixtureWrite(t, filepath.Join(root, "bin", "ssh"), []byte(launcher), 0700)
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, daemon)
	configureProbeProcess(cmd)
	cmd.Dir = root
	cmd.Env = []string{"HOME=" + filepath.Join(root, "home"), "PATH=" + filepath.Join(root, "bin") + ":/usr/bin:/bin:/usr/sbin:/sbin",
		"OTTO_PORT=" + port, "OTTO_SECRETS=file", "OTTO_SECRETS_ALLOW_PLAINTEXT=1", "OTTO_E2E=1", "OTTO_SELF_IMPROVE=0",
		"OTTO_CLI_UPDATE=0", "OTTO_ALT_LOOPBACK=0", "RUST_LOG=error", "TERM=xterm", "SHELL=/bin/sh"}
	for key, sub := range map[string]string{"TMPDIR": "tmp", "OTTO_DATA_DIR": "data", "OTTO_PLUGINS_HOME": "plugins",
		"OTTO_CONTEXT_ROOT": "context", "OTTO_SCRATCHES_HOME": "scratches", "OTTO_IDE_BUILD_CACHE_DIR": "ide",
		"CLAUDE_BIN": "no-claude", "OTTO_TAILSCALE_CLI": "no-tailscale"} {
		cmd.Env = append(cmd.Env, key+"="+filepath.Join(root, sub))
	}
	if plugins != "" {
		cmd.Env = append(cmd.Env, "OTTO_FIRST_PARTY_PLUGIN_DIR="+plugins, "OTTO_CONNECTORS_SSH_RUNTIME=1")
	}
	log, err := os.Create(filepath.Join(root, "daemon.log"))
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		log.Close()
		cancel()
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-exited:
		case <-time.After(4 * time.Second):
			t.Error("fixture daemon failed to stop")
		}
		log.Close()
		if t.Failed() {
			t.Logf("fixture daemon: %s", sshFixtureRead(t, log.Name()))
		}
	})
	waitSSHFixture(t, "fixture daemon listener ownership", func() bool {
		output, err := exec.Command(lsof, "-nP", "-a", "-p", fmt.Sprint(cmd.Process.Pid), "-iTCP:"+port, "-sTCP:LISTEN", "-Fn").Output()
		return err == nil && strings.Contains(string(output), "\nn"+address+"\n")
	})
	api := &sshFixtureDaemon{base: "http://" + address + "/api/v1"}
	api.token = api.require(t, "POST", "/onboarding/root", map[string]any{"display_name": "SSH Fixture", "password": "FixtureRootPass987!"})["token"].(string)
	api.workspace = api.require(t, "POST", "/workspaces", map[string]any{"name": "SSH Fixture", "root_path": filepath.Join(root, "workspace")})["id"].(string)
	return api
}

func (a *sshFixtureDaemon) request(t *testing.T, method, path string, data any) (int, []byte) {
	t.Helper()
	body, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(method, a.base+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	if a.token != "" {
		request.Header.Set("Authorization", "Bearer "+a.token)
	}
	client := &http.Client{Timeout: 17 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	result, err := io.ReadAll(io.LimitReader(response.Body, 1024*1024))
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, result
}

func (a *sshFixtureDaemon) require(t *testing.T, method, path string, data any) map[string]any {
	t.Helper()
	status, body := a.request(t, method, path, data)
	if status < 200 || status >= 300 {
		t.Fatalf("%s %s returned HTTP %d: %s", method, path, status, body)
	}
	var response map[string]any
	if len(body) > 0 {
		if err := json.Unmarshal(body, &response); err != nil {
			t.Fatal(err)
		}
	}
	return response
}

func (a *sshFixtureDaemon) waitScreen(t *testing.T, path, marker string) {
	t.Helper()
	waitSSHFixture(t, marker, func() bool {
		screen := a.require(t, "GET", path+"/screen", nil)
		return screen["live"] == true && strings.Contains(fmt.Sprint(screen["lines"]), marker)
	})
}

func waitSSHFixture(t *testing.T, description string, ready func() bool) {
	t.Helper()
	for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); time.Sleep(40 * time.Millisecond) {
		if ready() {
			return
		}
	}
	t.Fatalf("fixture did not observe %s", description)
}

func assertSSHFixtureEvents(t *testing.T, path string, operations ...string) {
	t.Helper()
	if path == "" {
		return
	}
	var observed []string
	scanner := bufio.NewScanner(bytes.NewReader(sshFixtureRead(t, path)))
	for scanner.Scan() {
		var event struct{ Operation, Outcome string }
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil || event.Outcome != "ok" {
			t.Fatalf("unexpected SSH worker witness record %s: %v", scanner.Bytes(), err)
		}
		observed = append(observed, event.Operation)
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(observed, operations) {
		t.Fatalf("expected SSH worker operations %v, saw %v", operations, observed)
	}
}

func sshFixtureRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func sshFixtureWrite(t *testing.T, path string, data []byte, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, data, mode); err != nil {
		t.Fatal(err)
	}
}
