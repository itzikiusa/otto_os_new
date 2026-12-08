package browser

import (
	"context"
	"github.com/gorilla/websocket"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestLightpandaDiscoveryCapturedPathsAndAuthoritativeOverride(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, "bin")
	os.Mkdir(bin, 0700)
	executable := filepath.Join(bin, "lightpanda")
	os.WriteFile(executable, []byte("private fixture, never executed"), 0700)
	paths := DiscoveryPaths{Home: home, Env: []string{"PATH=" + bin}, FixedBins: []string{}}
	configured := "  " + filepath.Join(home, "missing") + "  "
	if got := LocateLightpanda(&configured, paths); got != "" {
		t.Fatal("bad explicit override fell back", got)
	}
	if got := LocateLightpanda(nil, paths); got != executable {
		t.Fatal(got)
	}
	os.Chmod(executable, 0600)
	if got := LocateLightpanda(nil, paths); got != "" {
		t.Fatal("PATH found nonexecutable", got)
	}
	if got := LocateLightpanda(&executable, paths); got != executable {
		t.Fatal("explicit source is_file rejected nonexecutable", got)
	}
	local := filepath.Join(home, ".local", "bin")
	os.MkdirAll(local, 0700)
	candidate := filepath.Join(local, "lightpanda")
	os.WriteFile(candidate, []byte("x"), 0600)
	paths.Env = []string{}
	if got := LocateLightpanda(nil, paths); got != candidate {
		t.Fatal("explicit home not used", got)
	}
	paths.Home = ""
	if got := LocateLightpanda(nil, paths); got != "" {
		t.Fatal("ambient home leaked", got)
	}
}
func TestLightpandaOwnedLogAppendAndCopyTruncate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lightpanda.log")
	os.WriteFile(path, []byte("panic: keep crash\n"), 0600)
	file, e := openLightpandaLog(path)
	if e != nil {
		t.Fatal(e)
	}
	file.Close()
	raw, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(raw), "panic: keep crash") {
		t.Fatal(string(raw))
	}
	writer, e := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600)
	if e != nil {
		t.Fatal(e)
	}
	defer writer.Close()
	writer.Truncate(4097)
	old, _ := writer.Stat()
	rotated, e := copyTruncateLightpandaLog(path, 4096)
	if e != nil || !rotated {
		t.Fatal(rotated, e)
	}
	now, _ := os.Stat(path)
	if !os.SameFile(old, now) {
		t.Fatal("running log fd detached by rename")
	}
	writer.WriteString("after\n")
	raw, _ = os.ReadFile(path)
	if string(raw) != "after\n" {
		t.Fatal(string(raw))
	}
	backup, _ := os.Stat(path + ".1")
	if backup.Size() != 4097 {
		t.Fatal(backup.Size())
	}
}

func TestLightpandaReadinessRequiresWebSocketHandshake(t *testing.T) {
	httpPeer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	defer httpPeer.Close()
	_, port, _ := net.SplitHostPort(httpPeer.Listener.Addr().String())
	n, _ := strconv.ParseUint(port, 10, 16)
	if waitLightpandaReady(context.Background(), uint16(n), 30*time.Millisecond) {
		t.Fatal("TCP/HTTP success accepted as CDP")
	}
	endpoint := cdpPeer(t, func(*websocket.Conn, map[string]any) bool { return true })
	u, _ := url.Parse(endpoint)
	n, _ = strconv.ParseUint(u.Port(), 10, 16)
	if !waitLightpandaReady(context.Background(), uint16(n), time.Second) {
		t.Fatal("private WS handshake not accepted")
	}
}
