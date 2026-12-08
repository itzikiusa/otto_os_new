package clickhouse

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"otto/internal/dbconfig"
	"otto/internal/dbdrivers/model"
)

func TestNativeCLIPlanKeepsCredentialsAndSQLInOwnedPrivateFiles(t *testing.T) {
	parent := t.TempDir()
	if e := os.Chmod(parent, 0700); e != nil {
		t.Fatal(e)
	}
	password := "synthetic<&>\"'native-password"
	user := "native-user"
	cfg := model.FromConfig(dbconfig.ResolvedConfig{Engine: dbconfig.Clickhouse, Host: "127.0.0.1", Port: 9000, User: &user, Password: &password})
	query := "SELECT 'private-query-canary' FORMAT CSV"
	plan, e := PrepareNativeCLI(parent, filepath.Join(parent, "never-executed"), strings.Repeat("a", 64), cfg, query, "owned-id", map[string]string{"format_csv_delimiter": ";"})
	if e != nil {
		t.Fatal(e)
	}
	for _, arg := range plan.args {
		if strings.Contains(arg, password) || strings.Contains(arg, query) || strings.Contains(arg, "private-query-canary") {
			t.Fatal("credential/query escaped into argv")
		}
	}
	for _, entry := range []string{"client.xml", "query.sql"} {
		info, e := os.Stat(filepath.Join(plan.directory, entry))
		if e != nil || info.Mode().Perm() != 0600 {
			t.Fatal("private file permissions", entry, e)
		}
	}
	raw, e := os.ReadFile(filepath.Join(plan.directory, "client.xml"))
	if e != nil {
		t.Fatal(e)
	}
	if strings.Contains(string(raw), password) || !strings.Contains(string(raw), "&lt;&amp;&gt;") {
		t.Fatal("XML credential not escaped")
	}
	var decoded struct {
		Host     string `xml:"host"`
		User     string `xml:"user"`
		Password string `xml:"password"`
	}
	if e := xml.Unmarshal(raw, &decoded); e != nil {
		t.Fatal("private config XML roundtrip", e)
	}
	if decoded.Host != cfg.Host || decoded.User != user || decoded.Password != password {
		t.Fatal("private config connection text changed during XML escaping")
	}
	queryBytes, e := os.ReadFile(filepath.Join(plan.directory, "query.sql"))
	if e != nil || string(queryBytes) != query {
		t.Fatal("private query file changed", e)
	}
	if _, e = json.Marshal(plan); e == nil {
		t.Fatal("private plan serialized")
	}
	dir := plan.directory
	if e = plan.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(dir); !os.IsNotExist(e) {
		t.Fatal("unstarted owned profile retained", e)
	}
}
func TestNativeCLIPlanDoesNotActivateUnqualifiedTransportOrHostAssets(t *testing.T) {
	cfg := model.FromConfig(dbconfig.ResolvedConfig{Engine: dbconfig.Clickhouse, Host: "127.0.0.1", Port: 9000})
	for _, settings := range []map[string]string{{"format_schema": "../../private:Message"}, {"format_template_row": "outside.tpl"}, {"format_avro_schema_registry_url": "http://127.0.0.1/private"}, {"password": "hidden"}, {"readonly": "0"}} {
		if _, e := PrepareNativeCLI(t.TempDir(), "/not-executed", strings.Repeat("a", 64), cfg, "SELECT 1 FORMAT CSV", "owned", settings); e == nil {
			t.Fatal("unsupported authority accepted")
		}
	}
	cfg.TLS.Mode = dbconfig.Required
	parent := t.TempDir()
	if e := os.Chmod(parent, 0700); e != nil {
		t.Fatal(e)
	}
	plan, e := PrepareNativeCLI(parent, "/not-executed", strings.Repeat("a", 64), cfg, "SELECT 1 FORMAT CSV", "owned", nil)
	if e != nil {
		t.Fatal("source-equivalent TLS preparation rejected", e)
	}
	if plan.security == nil {
		t.Fatal("TLS preparation omitted owned source transport policy")
	}
	raw, e := os.ReadFile(filepath.Join(plan.directory, "client.xml"))
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(string(raw), "<secure>false</secure>") || !strings.Contains(string(raw), "<no-secure>true</no-secure>") || !strings.Contains(string(raw), "<session_timezone>UTC</session_timezone>") {
		t.Fatal("TLS relay/source timezone controls missing")
	}
	if e := plan.Close(context.Background()); e != nil || !plan.Joined() {
		t.Fatal("unstarted TLS preparation leaked its owner", e)
	}
}

func TestNativeCLITextRejectsLossyXMLValues(t *testing.T) {
	for _, value := range []string{"a\x00b", "a\x01b", string([]byte{0xff}), "\ufffe"} {
		if validNativeCLIText(value) {
			t.Fatal("lossy XML value accepted")
		}
	}
	for _, value := range []string{"", "β\t\n\r", "<&>\"'"} {
		if !validNativeCLIText(value) {
			t.Fatal("valid XML text rejected")
		}
	}
}

type nativeCLIControlledOwner struct {
	entered chan struct{}
	release chan struct{}
	calls   atomic.Int32
	joined  atomic.Bool
	fail    bool
}

func (o *nativeCLIControlledOwner) Close(context.Context) error {
	if o.calls.Add(1) == 1 {
		close(o.entered)
	}
	<-o.release
	if o.fail {
		return errors.New("unproved original lease")
	}
	o.joined.Store(true)
	return nil
}
func (o *nativeCLIControlledOwner) Joined() bool { return o.joined.Load() }
func TestNativeCLICloseWaiterExpiryRetainsOneOriginalWorker(t *testing.T) {
	owner := &nativeCLIControlledOwner{entered: make(chan struct{}), release: make(chan struct{})}
	plan := &NativeCLIPlan{directory: t.TempDir(), stream: owner}
	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan error, 1)
	go func() { first <- plan.Close(ctx) }()
	<-owner.entered
	cancel()
	if e := <-first; !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	expired, stop := context.WithCancel(context.Background())
	stop()
	if e := plan.Close(expired); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if owner.calls.Load() != 1 || plan.Joined() {
		t.Fatal("waiter replaced original owner or claimed proof")
	}
	close(owner.release)
	if e := plan.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if !plan.Joined() || owner.calls.Load() != 1 {
		t.Fatal("same original owner was not joined")
	}
}
func TestNativeCLIUnprovedCloseRetriesSameOwnerAndTerminalCleanupIsDistinct(t *testing.T) {
	owner := &nativeCLIControlledOwner{entered: make(chan struct{}), release: make(chan struct{}), fail: true}
	close(owner.release)
	dir := t.TempDir()
	plan := &NativeCLIPlan{directory: dir, stream: owner}
	if e := plan.Close(context.Background()); e == nil || plan.Joined() {
		t.Fatal("unproved native lease was discarded")
	}
	if _, e := os.Stat(dir); e != nil {
		t.Fatal("unproved private files removed", e)
	}
	owner.fail = false
	sentinel := errors.New("synthetic artifact EIO")
	plan.removeOwned = func(string) error { return sentinel }
	if e := plan.Close(context.Background()); !errors.Is(e, sentinel) || !plan.Joined() {
		t.Fatal("cleanup error lost positive join proof", e)
	}
	if e := plan.Close(context.Background()); !errors.Is(e, sentinel) || owner.calls.Load() != 2 {
		t.Fatal("terminal cleanup restarted native ownership", e)
	}
}
func TestNativeCLIStartIsOneShotAfterPureSetupFailure(t *testing.T) {
	plan := &NativeCLIPlan{binary: filepath.Join(t.TempDir(), "missing")}
	if _, e := plan.Start(context.Background()); e == nil {
		t.Fatal("missing artifact accepted")
	}
	if _, e := plan.Start(context.Background()); e == nil {
		t.Fatal("failed original attempt replaced")
	}
	if e := plan.Close(context.Background()); e != nil || !plan.Joined() {
		t.Fatal("setup owner not closed", e)
	}
}
func TestNativeCLIArtifactRejectsDeviceSymlinkAndChangedDigestWithoutLaunching(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "artifact")
	data := []byte("synthetic executable identity, never run")
	if e := os.WriteFile(p, data, 0700); e != nil {
		t.Fatal(e)
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	if e := verifyNativeCLIArtifact(context.Background(), p, digest); e != nil {
		t.Fatal(e)
	}
	fifo := filepath.Join(dir, "fifo")
	if e := syscall.Mkfifo(fifo, 0600); e != nil {
		t.Fatal(e)
	}
	for _, path := range []string{os.DevNull, fifo, filepath.Join(dir, "link")} {
		if path == filepath.Join(dir, "link") {
			if e := os.Symlink(p, path); e != nil {
				t.Fatal(e)
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		e := verifyNativeCLIArtifact(ctx, path, digest)
		cancel()
		if e == nil {
			t.Fatal("nonregular or symlink artifact accepted")
		}
	}
	if e := verifyNativeCLIArtifact(context.Background(), p, strings.Repeat("0", 64)); e == nil {
		t.Fatal("changed artifact accepted")
	}
}
