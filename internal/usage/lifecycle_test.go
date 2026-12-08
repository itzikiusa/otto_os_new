package usage

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// This subprocess is the Go test executable, never an installed ClickHouse.
func TestUsagePrivateChild(t *testing.T) {
	if os.Getenv("OTTO_USAGE_PRIVATE_CHILD") != "1" {
		return
	}
	if os.Getenv("CLICKHOUSE_WATCHDOG_ENABLE") != "0" {
		os.Exit(31)
	}
	var cfg string
	for _, arg := range os.Args {
		if strings.HasPrefix(arg, "--config-file=") {
			cfg = strings.TrimPrefix(arg, "--config-file=")
		}
	}
	b, e := os.ReadFile(cfg)
	if e != nil {
		os.Exit(32)
	}
	var v struct {
		Port   int    `xml:"http_port"`
		Listen string `xml:"listen_host"`
	}
	if xml.Unmarshal(b, &v) != nil || v.Listen != "127.0.0.1" {
		os.Exit(33)
	}
	listener, e := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(v.Port))
	if e != nil {
		os.Exit(34)
	}
	_ = http.Serve(listener, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ping" {
			io.WriteString(w, "Ok.\n")
			return
		}
		io.WriteString(w, "{\"private\":true}\n")
	}))
	os.Exit(0)
}
func TestOSStarterPrivateChildReaped(t *testing.T) {
	binary, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "private-clickhouse-fixture")
	body := "#!/bin/sh\nOTTO_USAGE_PRIVATE_CHILD=1 exec '" + strings.ReplaceAll(binary, "'", "'\\''") + "' -test.run='^TestUsagePrivateChild$' -- \"$@\"\n"
	if e = os.WriteFile(script, []byte(body), 0700); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	startupCtx, startupCancel := context.WithCancel(ctx)
	defer startupCancel()
	ch, e := StartClickHouse(startupCtx, script, filepath.Join(dir, "owned & <data>"), ClickHouseOptions{})
	if e != nil {
		t.Fatal(e)
	}
	// Cancelling readiness after success must not terminate the adopted server.
	startupCancel()
	pid := ch.PID()
	if pid == nil || *pid <= 0 {
		t.Fatal(pid)
	}
	rows, e := ch.QueryRows(ctx, "SELECT private")
	if e != nil || len(rows) != 1 || rows[0].(map[string]any)["private"] != true {
		t.Fatal(rows, e)
	}
	if e = ch.Close(); e != nil {
		t.Fatal(e)
	}
	if e = syscall.Kill(*pid, 0); !errors.Is(e, syscall.ESRCH) {
		t.Fatalf("owned child still present pid=%d: %v", *pid, e)
	}
	if e = ch.Close(); e != nil {
		t.Fatal(e)
	}
}

type fakeReclaimer struct {
	command string
	signals []syscall.Signal
	live    bool
	waits   int
}

func (f *fakeReclaimer) Command(context.Context, uint32) (string, error) { return f.command, nil }
func (f *fakeReclaimer) Signal(_ uint32, s syscall.Signal) error {
	f.signals = append(f.signals, s)
	return nil
}
func (f *fakeReclaimer) Alive(uint32) bool                          { return f.live }
func (f *fakeReclaimer) Sleep(context.Context, time.Duration) error { f.waits++; return nil }
func TestReclaimPIDIdentityAndSourceBounds(t *testing.T) {
	dir := t.TempDir()
	if e := os.WriteFile(filepath.Join(dir, "status"), []byte("junk\n PID: not-a-pid\nPID: 42\n"), 0600); e != nil {
		t.Fatal(e)
	}
	for _, command := range []string{"other-server --path=" + dir, "clickhouse --path=/different/owned-dir"} {
		f := &fakeReclaimer{command: command, live: true}
		ReclaimDir(context.Background(), dir, f)
		if len(f.signals) != 0 {
			t.Fatalf("signalled reused PID: %#v", f)
		}
	}
	f := &fakeReclaimer{command: "clickhouse server --path=" + dir, live: true}
	ReclaimDir(context.Background(), dir, f)
	if len(f.signals) != 0 || f.waits != 0 {
		t.Fatal(f)
	}
	for _, raw := range []string{"PID: -1", "PID: 4294967296", "pid: 3", "unrelated 4"} {
		if p := ParseStatusPID(raw); p != nil {
			t.Fatal(raw, *p)
		}
	}
	if p := ParseStatusPID("PID: invalid\nPID: 4294967295"); p == nil || *p != 4294967295 {
		t.Fatal(p)
	}
}
func TestForegroundCompletionClockAndBackgroundDoesNotStamp(t *testing.T) {
	now := time.Unix(100, 0)
	var clockMu sync.Mutex
	clock := func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return now }
	advance := func(d time.Duration) { clockMu.Lock(); now = now.Add(d); clockMu.Unlock() }
	started, finish := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(started); <-finish; io.WriteString(w, "{}\n") }))
	defer server.Close()
	starter := &fixtureStarter{url: server.URL}
	ch, e := StartClickHouse(context.Background(), "fixture", t.TempDir(), ClickHouseOptions{Starter: starter, Now: clock})
	if e != nil {
		t.Fatal(e)
	}
	defer ch.Close()
	result := make(chan error, 1)
	go func() { result <- ch.Exec(context.Background(), "CREATE T") }()
	<-started
	advance(time.Hour)
	if ok, e := ch.MaybePark(context.Background(), time.Minute); ok || e != nil {
		t.Fatal(ok, e)
	}
	close(finish)
	if e = <-result; e != nil {
		t.Fatal(e)
	}
	if ok, _ := ch.MaybePark(context.Background(), time.Minute); ok {
		t.Fatal("foreground stamped at start instead of completion")
	}
	l, e := ch.WakeBackground(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	advance(2 * time.Minute)
	l.Close()
	if ok, e := ch.MaybePark(context.Background(), time.Minute); !ok || e != nil {
		t.Fatal("background prolonged idle", ok, e)
	}
}
func TestQueryBatchConcurrentOrderedAndAllOrNothing(t *testing.T) {
	arrived := make(chan struct{}, 2)
	release := make(chan struct{})
	ch, _ := openFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		arrived <- struct{}{}
		<-release
		if strings.HasPrefix(string(b), "bad") {
			w.WriteHeader(500)
			io.WriteString(w, "query failure")
			return
		}
		io.WriteString(w, "{\"sql\":"+strconv.Quote(string(b))+"}\n")
	}))
	type result struct {
		rows [][]any
		e    error
	}
	done := make(chan result, 1)
	go func() { r, e := ch.QueryBatch(context.Background(), []string{"first", "second"}); done <- result{r, e} }()
	for i := 0; i < 2; i++ {
		select {
		case <-arrived:
		case <-time.After(time.Second):
			t.Fatal("batch not concurrent")
		}
	}
	close(release)
	r := <-done
	if r.e != nil || r.rows[0][0].(map[string]any)["sql"] != "first\nFORMAT JSONEachRow" || r.rows[1][0].(map[string]any)["sql"] != "second\nFORMAT JSONEachRow" {
		t.Fatal(r)
	}
	rows, e := ch.QueryBatch(context.Background(), []string{"bad", "good"})
	if e == nil || rows != nil {
		t.Fatal(rows, e)
	}
}
func TestCloseCancelsInflightHTTP(t *testing.T) {
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		close(started)
		<-r.Context().Done()
	}))
	defer server.Close()
	starter := &fixtureStarter{url: server.URL}
	ch, e := StartClickHouse(context.Background(), "fixture", t.TempDir(), ClickHouseOptions{Starter: starter})
	if e != nil {
		t.Fatal(e)
	}
	done := make(chan error, 1)
	go func() { done <- ch.Exec(context.Background(), "CREATE T") }()
	<-started
	if e = ch.Close(); e != nil {
		t.Fatal(e)
	}
	select {
	case e = <-done:
		if e == nil {
			t.Fatal("cancel returned success")
		}
	case <-time.After(time.Second):
		t.Fatal("request not canceled")
	}
}
