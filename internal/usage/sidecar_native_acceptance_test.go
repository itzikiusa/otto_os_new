package usage

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const sidecarNativeFixtureEnv = "OTTO_SIDECAR_NATIVE_ACCEPTANCE_20261026"

// Inert during ordinary discovery. The explicitly launched test executable is
// the server AND descendant: neither installed ClickHouse nor a shell child is
// adopted as cleanup authority. Descendants inherit the original owned group.
func TestSidecarNativeAcceptanceHelper(t *testing.T) {
	mode := os.Getenv(sidecarNativeFixtureEnv)
	if mode == "" {
		return
	}
	root := os.Getenv("OTTO_SIDECAR_NATIVE_FIXTURE_ROOT")
	if root == "" || !filepath.IsAbs(root) {
		os.Exit(61)
	}
	// Fixture-only deadman bounds a broken group-retirement mutation. It never
	// signals any PID; the original Stream must still positively join it.
	time.AfterFunc(12*time.Second, func() { os.Exit(62) })
	if mode == "descendant" {
		signal.Ignore(syscall.SIGTERM)
		listener, err := net.Listen("unix", filepath.Join(root, "descendant.sock"))
		if err != nil {
			os.Exit(63)
		}
		listener.(*net.UnixListener).SetUnlinkOnClose(false)
		if os.WriteFile(filepath.Join(root, "descendant-ready"), []byte("ready"), 0600) != nil {
			os.Exit(64)
		}
		// Retain both inherited output descriptors, even while otherwise idle.
		_, _ = fmt.Fprintln(os.Stdout, "owned descendant stdout")
		_, _ = fmt.Fprintln(os.Stderr, "owned descendant stderr")
		for {
			connection, err := listener.Accept()
			if err != nil {
				os.Exit(65)
			}
			_ = connection.Close()
		}
	}
	if mode != "escalation" && mode != "graceful" {
		os.Exit(66)
	}
	if os.Getenv("CLICKHOUSE_WATCHDOG_ENABLE") != "0" {
		os.Exit(67)
	}
	terms := make(chan os.Signal, 1)
	signal.Notify(terms, syscall.SIGTERM)
	go func() {
		<-terms
		if os.WriteFile(filepath.Join(root, "term-observed"), []byte("TERM"), 0600) != nil {
			os.Exit(68)
		}
		if mode == "graceful" {
			// Flush after an observable interval: immediate KILL loses this marker.
			time.Sleep(75 * time.Millisecond)
			file, err := os.OpenFile(filepath.Join(root, "flush-complete"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				os.Exit(69)
			}
			_, err = file.WriteString("flushed before original native exit\n")
			if err != nil || file.Sync() != nil || file.Close() != nil {
				os.Exit(70)
			}
			os.Exit(0)
		}
		// Escalation leader deliberately survives TERM; Close must retire group.
	}()
	if mode == "escalation" {
		binary, err := os.Executable()
		if err != nil {
			os.Exit(71)
		}
		child := exec.Command(binary, "-test.run=^TestSidecarNativeAcceptanceHelper$")
		for _, entry := range os.Environ() {
			if !strings.HasPrefix(entry, sidecarNativeFixtureEnv+"=") {
				child.Env = append(child.Env, entry)
			}
		}
		child.Env = append(child.Env, sidecarNativeFixtureEnv+"=descendant")
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		// No Setpgid: this exact original child remains inside the server group.
		if child.Start() != nil {
			os.Exit(72)
		}
		go func() { _ = child.Wait() }()
		deadline := time.Now().Add(3 * time.Second)
		for {
			if _, err := os.Stat(filepath.Join(root, "descendant-ready")); err == nil {
				break
			}
			if time.Now().After(deadline) {
				os.Exit(73)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	var cfg string
	for _, arg := range os.Args {
		if strings.HasPrefix(arg, "--config-file=") {
			cfg = strings.TrimPrefix(arg, "--config-file=")
		}
	}
	data, err := os.ReadFile(cfg)
	var config struct {
		Port   int    `xml:"http_port"`
		Listen string `xml:"listen_host"`
	}
	if err != nil || xml.Unmarshal(data, &config) != nil || config.Listen != "127.0.0.1" {
		os.Exit(74)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(config.Port))
	if err != nil {
		os.Exit(75)
	}
	_ = http.Serve(listener, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ping" {
			_, _ = io.WriteString(w, "Ok.\n")
		}
	}))
	os.Exit(76)
}

func startNativeAcceptanceSidecar(t *testing.T, mode string) (*ownedSidecarProcess, string, string) {
	t.Helper()
	// Socket paths must be short even when the coordinator has a long TMPDIR.
	root, err := os.MkdirTemp("/tmp", "otto-sc-native-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(sidecarNativeFixtureEnv, mode)
	t.Setenv("OTTO_SIDECAR_NATIVE_FIXTURE_ROOT", root)
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'" }
	script := filepath.Join(root, "server")
	body := "#!/bin/sh\nexec " + quote(binary) + " -test.run='^TestSidecarNativeAcceptanceHelper$' -- \"$@\"\n"
	if err := os.WriteFile(script, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "data")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	starter := OSStarter{}
	if err := starter.Prepare(ctx, dir); err != nil {
		t.Fatal(err)
	}
	process, _, err := starter.Start(ctx, script, dir)
	if err != nil {
		t.Fatal(err)
	}
	// Register original-owner cleanup before any assertion; LIFO joins the owner
	// before environment restoration and fixture removal. No status PID is used.
	t.Cleanup(func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := process.Stop(ctx); err != nil {
			t.Errorf("original fixture owner cleanup: %v", err)
		}
	})
	p, ok := process.(*ownedSidecarProcess)
	if !ok {
		t.Fatalf("OSStarter returned %T instead of owned process", process)
	}
	return p, root, dir
}

func assertNativeSidecarJoined(t *testing.T, p *ownedSidecarProcess, dir string) {
	t.Helper()
	if !p.stream.Joined() || p.Alive() || !p.stopped {
		t.Fatalf("Stop returned without original positive join: joined=%t alive=%t stopped=%t", p.stream.Joined(), p.Alive(), p.stopped)
	}
	select {
	case <-p.waitDone:
	default:
		t.Fatal("Stop returned before its Wait monitor joined")
	}
	readersDone := make(chan struct{})
	go func() { p.readers.Wait(); close(readersDone) }()
	select {
	case <-readersDone:
	case <-time.After(time.Second):
		t.Fatal("owned output readers remain blocked after Stop")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := p.executor.Close(ctx); err != nil {
		t.Fatalf("executor callbacks/leases remain unjoined: %v", err)
	}
	entries, err := filepath.Glob(filepath.Join(dir, ".server-owner-*"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("original owner scratch retained after proved join: %v %v", entries, err)
	}
}

func TestOwnedSidecarNativeDescendantEscalationJoinsOriginalGroup(t *testing.T) {
	p, root, dir := startNativeAcceptanceSidecar(t, "escalation")
	connection, err := net.DialTimeout("unix", filepath.Join(root, "descendant.sock"), time.Second)
	if err != nil {
		t.Fatalf("real descendant was never ready: %v", err)
	}
	_ = connection.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	started := time.Now()
	if err := p.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed > 4*time.Second {
		t.Errorf("retirement missed bounded escalation (fixture deadman is 12s): %v", elapsed)
	}
	if data, err := os.ReadFile(filepath.Join(root, "term-observed")); err != nil || string(data) != "TERM" {
		t.Errorf("no graceful original TERM before escalation: %q %v", data, err)
	}
	assertNativeSidecarJoined(t, p, dir)
	if connection, err := net.DialTimeout("unix", filepath.Join(root, "descendant.sock"), 100*time.Millisecond); err == nil {
		_ = connection.Close()
		t.Fatal("descendant retained its live socket after positive group join")
	}
}

func TestOwnedSidecarNativeGracefulFlushPrecedesPositiveJoin(t *testing.T) {
	p, root, dir := startNativeAcceptanceSidecar(t, "graceful")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := p.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "flush-complete")); err != nil || string(data) != "flushed before original native exit\n" {
		t.Errorf("graceful flush lost before native join: %q %v", data, err)
	}
	assertNativeSidecarJoined(t, p, dir)
}
