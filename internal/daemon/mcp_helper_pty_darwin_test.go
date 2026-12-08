//go:build darwin

package daemon

// Coordinator opt-in actual process proof. Normal component gates do not
// substitute for the enabled finished-ottod plus independently recorded SHA gate.
// The private provider shim parses source-generated Codex TOML, then replaces
// itself with that actual helper image. It is not an MCP implementation.
import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/pelletier/go-toml/v2"
	"golang.org/x/sys/unix"
	"otto/internal/auth"
	"otto/internal/pty"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/workspaces"
)

const mcpPTYShimFlag = "OTTO_TEST_MCP_PROVIDER_SHIM"

type mcpPTYExecProof struct {
	Helper string   `json:"helper"`
	Args   []string `json:"args"`
	PID    int      `json:"pid"`
}

// This test name is selected only in the private PTY provider subprocess. The
// coordinator parent test never substitutes a test executable for mcp-tools.
func TestMCPPTYSourceProviderShim(t *testing.T) {
	if os.Getenv(mcpPTYShimFlag) != "1" {
		t.Skip("private provider shim subprocess only")
	}
	start := -1
	for i, arg := range os.Args {
		if arg == "--" {
			start = i + 1
			break
		}
	}
	if start < 0 {
		t.Fatal("provider delimiter absent")
	}
	var lines []string
	for i := start; i+1 < len(os.Args); i++ {
		if os.Args[i] == "-c" && strings.HasPrefix(os.Args[i+1], "mcp_servers.otto.") {
			lines = append(lines, os.Args[i+1])
			i++
		}
	}
	var config struct {
		Servers map[string]struct {
			Command string   `toml:"command"`
			Args    []string `toml:"args"`
		} `toml:"mcp_servers"`
	}
	if err := toml.Unmarshal([]byte(strings.Join(lines, "\n")), &config); err != nil {
		t.Fatal("source Codex override parse failed")
	}
	server, ok := config.Servers["otto"]
	expected := os.Getenv("OTTO_TEST_MCP_EXPECTED_HELPER")
	if !ok || !filepath.IsAbs(expected) || server.Command != expected || len(server.Args) != 3 || server.Args[0] != "mcp-tools" || server.Args[1] != "--config" || !filepath.IsAbs(server.Args[2]) {
		t.Fatal("source overrides did not select exact finished daemon/config helper")
	}
	actual, err := os.ReadFile(server.Command)
	if err != nil {
		t.Fatal("finished helper unavailable")
	}
	digest := sha256.Sum256(actual)
	if hex.EncodeToString(digest[:]) != os.Getenv("OTTO_TEST_MCP_BINARY_SHA256") {
		t.Fatal("finished helper artifact changed")
	}
	terminal, err := unix.IoctlGetTermios(int(os.Stdin.Fd()), unix.TIOCGETA)
	if err != nil {
		t.Fatal("provider stdin is not actual PTY")
	}
	terminal.Lflag &^= unix.ECHO
	if err = unix.IoctlSetTermios(int(os.Stdin.Fd()), unix.TIOCSETA, terminal); err != nil {
		t.Fatal("could not disable private PTY input echo")
	}
	proof, _ := json.Marshal(mcpPTYExecProof{Helper: server.Command, Args: server.Args, PID: os.Getpid()})
	if err = os.WriteFile(os.Getenv("OTTO_TEST_MCP_EXEC_PROOF"), proof, 0600); err != nil {
		t.Fatal("cannot publish private nonsecret exec proof")
	}
	// Force actual --config credentials/base resolution rather than success from
	// inherited session environment. No token/config bytes are logged or emitted.
	scrub := map[string]bool{"OTTO_MCP_TOKEN": true, "OTTO_MCP_BASE": true, "OTTO_SESSION_ID": true, "OTTO_WORKSPACE_ID": true, "OTTO_SESSION_SOURCE": true, "OTTO_MCP_PROFILES": true}
	clean := []string{}
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if !scrub[key] {
			clean = append(clean, entry)
		}
	}
	if err = syscall.Exec(server.Command, append([]string{server.Command}, server.Args...), clean); err != nil {
		t.Fatal("actual daemon exec failed")
	}
}

type mcpActualPTYFixture struct {
	app                *application
	store              *state.Store
	peer               *httptest.Server
	cancel             context.CancelFunc
	helper, hash, home string
	user               string
	workspace          workspaces.Workspace
}

func newMCPActualPTYFixture(t *testing.T) *mcpActualPTYFixture {
	t.Helper()
	binary := os.Getenv("OTTO_TEST_MCP_BINARY")
	expected := os.Getenv("OTTO_TEST_MCP_BINARY_SHA256")
	if binary == "" && expected == "" {
		t.Skip("coordinator-only actual helper gate: supply finished daemon artifact and independently recorded SHA; this skip is not process proof")
	}
	if !filepath.IsAbs(binary) || len(expected) != 64 {
		t.Fatal("coordinator must explicitly supply finished OTTO_TEST_MCP_BINARY and independently recorded OTTO_TEST_MCP_BINARY_SHA256")
	}
	canonical, err := filepath.EvalSymlinks(binary)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(canonical)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		t.Fatal("expected finished executable regular daemon")
	}
	raw, err := os.ReadFile(canonical)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != expected {
		t.Fatal("finished daemon SHA mismatch")
	}
	ctx, cancel := context.WithCancel(context.Background())
	store, err := featureFixtureStore(ctx, t.TempDir())
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	peer := httptest.NewUnstartedServer(http.NotFoundHandler())
	options := privateFixtureBootOptions(t)
	home, _ := options.Home()
	options.MCPToolsBinary = canonical
	options.Environment = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "NO_PROXY=*"}
	options.Secrets = secrets.NewFileStore(t.TempDir())
	options.apiOrigin = "http://" + peer.Listener.Addr().String()
	for key, value := range map[string]string{settings.OttoMCPEnabledKey: "true", "mcp_otto_server_enabled": "true", "mcp_health_interval_secs": "0", "process_sandbox": `{"enabled":false}`, sessionmanager.SessionPersistenceSetting: "false"} {
		if err = settings.New(store).Put(ctx, key, []byte(value)); err != nil {
			peer.Close()
			cancel()
			store.Close()
			t.Fatal(err)
		}
	}
	app, err := newApplication(ctx, store, options)
	if err != nil {
		peer.Close()
		cancel()
		store.Close()
		t.Fatal(err)
	}
	peer.Config.Handler = app.handler
	peer.Start()
	f := &mcpActualPTYFixture{app: app, store: store, peer: peer, cancel: cancel, helper: canonical, hash: expected, home: home}
	t.Cleanup(func() { app.Close(); cancel(); peer.Close(); store.Close() })
	user, _ := seedAccount(t, &bootFixture{app: app, store: store, options: options}, "actual-mcp-pty-owner", true)
	f.user = user.ID
	f.workspace, err = workspaces.New(store).Create(ctx, "Actual MCP PTY private workspace", t.TempDir(), user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if app.mcpBoot.sessionMCP == nil || app.mcpBoot.launchers != app.mcpBoot.sessionMCP.Launchers() {
		t.Fatal("actual configured boot service/launchers identity missing")
	}
	// Read-only test observation of private composition identity; no unsafe,
	// production accessor, mutable transport or alternate authority is introduced.
	actualMCP := reflect.ValueOf(app.sessions).Elem().FieldByName("options").FieldByName("MCP").Pointer()
	if actualMCP != reflect.ValueOf(app.mcpBoot.sessionMCP).Pointer() {
		t.Fatal("manager does not borrow boot's exact MCP service")
	}
	return f
}

func (f *mcpActualPTYFixture) spawn(t *testing.T) (sessionmodel.Session, *pty.Handle, mcpPTYExecProof) {
	t.Helper()
	testBinary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	proofPath := filepath.Join(t.TempDir(), "exec-proof.json")
	provider := "codex"
	title := "Source generated MCP PTY fixture"
	spec := pty.CommandSpec{Program: testBinary, Args: []string{"-test.run=^TestMCPPTYSourceProviderShim$", "--"}, CWD: &f.workspace.RootPath, Env: [][2]string{{mcpPTYShimFlag, "1"}, {"OTTO_TEST_MCP_EXPECTED_HELPER", f.helper}, {"OTTO_TEST_MCP_BINARY_SHA256", f.hash}, {"OTTO_TEST_MCP_EXEC_PROOF", proofPath}, {"HOME", f.home}, {"PATH", "/usr/bin:/bin"}, {"HTTP_PROXY", ""}, {"HTTPS_PROXY", ""}, {"ALL_PROXY", ""}, {"http_proxy", ""}, {"https_proxy", ""}, {"all_proxy", ""}, {"NO_PROXY", "*"}, {"no_proxy", "*"}}}
	row, err := f.app.sessions.Create(context.Background(), f.workspace, f.user, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, Title: &title, Meta: json.RawMessage(`{"browser":false}`)}, &spec)
	if err != nil {
		t.Fatal(err)
	}
	handle := f.app.sessions.LiveHandle(row.ID)
	if handle == nil {
		t.Fatal("configured actual provider did not enter manager live state")
	}
	var proof mcpPTYExecProof
	deadline := time.Now().Add(10 * time.Second)
	for {
		raw, readErr := os.ReadFile(proofPath)
		if readErr == nil {
			if json.Unmarshal(raw, &proof) != nil {
				t.Fatal("invalid nonsecret exec proof")
			}
			break
		}
		if !errors.Is(readErr, os.ErrNotExist) || time.Now().After(deadline) || handle.HasExited() {
			t.Fatal("actual source-generated provider/helper did not initialize")
		}
		time.Sleep(time.Millisecond)
	}
	if proof.Helper != f.helper || proof.PID != handle.PID() {
		t.Fatal("actual helper did not replace owned provider PID")
	}
	return row, handle, proof
}

type mcpPTYRPC struct {
	pending []byte
	output  *pty.OutputSubscription
	manager *sessionmanager.Manager
	id      string
}

func (r *mcpPTYRPC) exchange(t *testing.T, message any, want float64) map[string]any {
	t.Helper()
	raw, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err = r.manager.Input(ctx, r.id, append(raw, '\n')); err != nil {
		t.Fatal("owned PTY input failed")
	}
	for {
		for {
			end := bytes.IndexByte(r.pending, '\n')
			if end < 0 {
				break
			}
			line := bytes.TrimSpace(r.pending[:end])
			r.pending = r.pending[end+1:]
			var value map[string]any
			if json.Unmarshal(line, &value) == nil && value["id"] == want {
				if value["error"] != nil {
					t.Fatal("actual helper RPC returned error")
				}
				return value
			}
		}
		chunk, err := r.output.Recv(ctx)
		if err != nil {
			t.Fatal("actual helper did not produce expected RPC response")
		}
		r.pending = append(r.pending, chunk...)
	}
}
func mcpPTYHandshakeAndCredential(t *testing.T, f *mcpActualPTYFixture, row sessionmodel.Session, handle *pty.Handle, proof mcpPTYExecProof) string {
	t.Helper()
	output := handle.Subscribe()
	defer output.Close()
	rpc := mcpPTYRPC{output: output, manager: f.app.sessions, id: row.ID}
	initialize := rpc.exchange(t, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "actual-private-pty-fixture", "version": "1"}}}, 1)
	result, _ := initialize["result"].(map[string]any)
	server, _ := result["serverInfo"].(map[string]any)
	if result["protocolVersion"] != "2024-11-05" || server["name"] != "otto" {
		t.Fatal("actual daemon helper initialization mismatch")
	}
	ping := rpc.exchange(t, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "ping"}, 2)
	if value, ok := ping["result"].(map[string]any); !ok || len(value) != 0 {
		t.Fatal("actual helper ping mismatch")
	}
	listed := rpc.exchange(t, map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{"name": "otto_list_workspaces", "arguments": map[string]any{}}}, 3)
	value, _ := listed["result"].(map[string]any)
	body, _ := json.Marshal(value)
	if value["isError"] == true || !bytes.Contains(body, []byte(f.workspace.ID)) {
		t.Fatal("helper did not reach actual loopback workspace endpoint with source config credentials")
	}
	credentialPath := proof.Args[2]
	info, err := os.Stat(credentialPath)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("actual source credential file mode mismatch")
	}
	var credential struct {
		Token, Base string
		SessionID   string `json:"session_id"`
		WorkspaceID string `json:"workspace_id"`
	}
	raw, err := os.ReadFile(credentialPath)
	if err != nil || json.Unmarshal(raw, &credential) != nil {
		t.Fatal("actual source credential file unavailable")
	}
	if credential.Token == "" || credential.Base != f.peer.URL || credential.SessionID != row.ID || credential.WorkspaceID != f.workspace.ID {
		t.Fatal("actual source config lost explicit origin or session/workspace binding")
	}
	caller, err := auth.New(f.store).Authenticate(context.Background(), credential.Token)
	if err != nil || caller.ManagedSessionID == nil || *caller.ManagedSessionID != row.ID {
		t.Fatal("actual source helper token not bound by shared durable auth authority")
	}
	return credential.Token
}
func mcpPTYRequireJoined(t *testing.T, handle *pty.Handle) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := handle.Wait(ctx); err != nil {
		t.Fatal("owned actual helper was not reaped")
	}
	select {
	case <-handle.OutputClosed():
	case <-ctx.Done():
		t.Fatal("owned actual helper output reader was not joined")
	}
}

func TestMCPActualConfiguredSessionHelperPTY(t *testing.T) {
	f := newMCPActualPTYFixture(t)
	row, handle, proof := f.spawn(t)
	token := mcpPTYHandshakeAndCredential(t, f, row, handle, proof)
	if err := f.app.sessions.KillSession(context.Background(), row.ID); err != nil {
		t.Fatal(err)
	}
	mcpPTYRequireJoined(t, handle)
	if _, err := auth.New(f.store).Authenticate(context.Background(), token); err == nil {
		t.Fatal("explicitly retired actual helper retained valid session credential")
	}
	if _, err := os.Stat(proof.Args[2]); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("retired helper config retained source credential material")
	}
}

func TestMCPActualConfiguredSessionHelperPTYCancellation(t *testing.T) {
	f := newMCPActualPTYFixture(t)
	row, handle, proof := f.spawn(t)
	token := mcpPTYHandshakeAndCredential(t, f, row, handle, proof)
	// Source nonheld generations are killed/retired on daemon cancellation;
	// held-generation credential preservation is a separate sessionmcp gate.
	f.cancel()
	f.app.Close()
	mcpPTYRequireJoined(t, handle)
	if _, err := auth.New(f.store).Authenticate(context.Background(), token); err == nil {
		t.Fatal("canceled nonheld actual helper retained valid session credential")
	}
	if _, err := os.Stat(proof.Args[2]); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("canceled nonheld helper config retained credential material")
	}
}
