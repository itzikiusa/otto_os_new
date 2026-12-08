package supervisor

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/desktop/bridge"
)

func TestSourcePlistSecretSelectionAndXMLValues(t *testing.T) {
	f := newFixtureSupervisor(t, "v1")
	generation := filepath.Join(f.root, "owned-generation<&>")
	values := func(raw []byte) map[string]string {
		result := map[string]string{}
		decoder := xml.NewDecoder(bytes.NewReader(raw))
		key := ""
		for {
			token, err := decoder.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal("invalid actual plist XML", err)
			}
			element, ok := token.(xml.StartElement)
			if !ok {
				continue
			}
			if element.Name.Local == "key" {
				if err = decoder.DecodeElement(&key, &element); err != nil {
					t.Fatal(err)
				}
			} else if element.Name.Local == "string" || element.Name.Local == "integer" {
				var v string
				if err = decoder.DecodeElement(&v, &element); err != nil {
					t.Fatal(err)
				}
				result[key] = v
			}
		}
		return result
	}
	raw, err := f.s.plist(generation)
	if err != nil {
		t.Fatal(err)
	}
	fresh := values(raw)
	if fresh["OTTO_SECRETS"] != "encrypted" || fresh["OTTO_SECRETS_ALLOW_PLAINTEXT"] != "" {
		t.Fatal(fresh)
	}
	if fresh["OTTO_SQL_AST_BIN"] != filepath.Join(generation, "otto-sql-ast") || fresh["OTTO_UI_DIST_DIR"] != filepath.Join(generation, "ui") {
		t.Fatal("canonical generation lost or XML not escaped", fresh)
	}
	if fresh["ProcessType"] != "Interactive" || fresh["ExitTimeOut"] != "30" {
		t.Fatal(fresh)
	}
	if err = os.MkdirAll(f.options.DataDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(f.options.DataDir, "secrets.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	raw, err = f.s.plist(generation)
	if err != nil {
		t.Fatal(err)
	}
	legacy := values(raw)
	if legacy["OTTO_SECRETS"] != "file" || legacy["OTTO_SECRETS_ALLOW_PLAINTEXT"] != "1" {
		t.Fatal(legacy)
	}
}
func TestSourceEnsureCoalescesAcrossServicesWithoutBlockingSecondStatus(t *testing.T) {
	f := newFixtureSupervisor(t, "v1")
	if _, err := f.s.DaemonInstall(context.Background()); err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	var healthCalls atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/health" && healthCalls.Add(1) == 1 {
			close(started)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		if r.URL.Path == "/api/v1/meta" {
			fmt.Fprint(w, `{"version":"v1"}`)
		} else {
			w.WriteHeader(200)
		}
	}))
	defer peer.Close()
	options := f.options
	options.APIOrigin = peer.URL
	first, err := New(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close(context.Background())
	second, err := New(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close(context.Background())
	f.callsMu.Lock()
	before := len(f.calls)
	f.callsMu.Unlock()
	finished := make(chan error, 1)
	go func() { _, err := first.DaemonStart(context.Background()); finished <- err }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("first ensure did not enter actual health request")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	report, err := second.DaemonStart(ctx)
	if err != nil || !report.Healthy {
		t.Fatal("coalesced caller did not get immediate actual status", report, err)
	}
	unblock()
	select {
	case err = <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("first ensure did not finish")
	}
	f.callsMu.Lock()
	defer f.callsMu.Unlock()
	if len(f.calls) != before || len(f.reports) != 1 {
		t.Fatal("duplicate installer/publication ran", len(f.calls)-before, len(f.reports))
	}
}
func TestSourceLoadedBootWaitNeverKillsOrReinstalls(t *testing.T) {
	f := newFixtureSupervisor(t, "v1")
	if _, err := f.s.DaemonInstall(context.Background()); err != nil {
		t.Fatal(err)
	}
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/meta" {
			fmt.Fprint(w, `{"version":"v1"}`)
		} else {
			w.WriteHeader(503)
		}
	}))
	defer peer.Close()
	f.s.health.CloseIdleConnections()
	client, err := NewHealthClient(peer.URL)
	if err != nil {
		t.Fatal(err)
	}
	f.s.health = client
	var calls [][]string
	f.s.commands = CommandRunnerFunc(func(_ context.Context, args ...string) (CommandResult, error) {
		calls = append(calls, append([]string(nil), args...))
		return CommandResult{Success: true}, nil
	})
	before := f.s.clock.Now()
	report, err := f.s.DaemonStart(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if report.Healthy || !report.Installed || report.Detail != notAnsweringDetail(40*time.Second) {
		t.Fatal(report)
	}
	if f.s.clock.Now().Sub(before) != 40*time.Second {
		t.Fatal("source boot wait changed", f.s.clock.Now().Sub(before))
	}
	if len(calls) != 2 || strings.Join(calls[0], " ") != "print "+f.s.target() || strings.Join(calls[1], " ") != "kickstart "+f.s.target() {
		t.Fatal("Start killed or reinstalled live job", calls)
	}
	status, err := f.s.DaemonStatus(context.Background())
	if err != nil || status.Detail != report.Detail || status.DaemonVersion == nil || *status.DaemonVersion != "v1" {
		t.Fatal(status, err)
	}
	f.callsMu.Lock()
	defer f.callsMu.Unlock()
	if len(f.reports) != 2 || f.reports[0].Healthy || f.reports[1].Healthy {
		t.Fatal(f.reports)
	}
}
func TestSourceBootstrapRetriesAndRejectsUnregisteredSuccess(t *testing.T) {
	for _, unregistered := range []bool{false, true} {
		t.Run(fmt.Sprint(unregistered), func(t *testing.T) {
			f := newFixtureSupervisor(t, "v1")
			loaded := false
			attempts := 0
			var calls [][]string
			f.s.commands = CommandRunnerFunc(func(_ context.Context, args ...string) (CommandResult, error) {
				calls = append(calls, append([]string(nil), args...))
				switch args[0] {
				case "print":
					return CommandResult{Success: loaded}, nil
				case "bootout":
					loaded = false
				case "bootstrap":
					attempts++
					if attempts <= 3 {
						return CommandResult{Stderr: "synthetic asynchronous unload"}, nil
					}
					loaded = !unregistered
				}
				return CommandResult{Success: true}, nil
			})
			_, err := f.s.DaemonInstall(context.Background())
			if unregistered {
				if err == nil || !strings.Contains(err.Error(), "not loaded") {
					t.Fatal("unregistered bootstrap reported success", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if attempts != 4 {
				t.Fatal("source retry was dropped", attempts)
			}
			for _, args := range calls {
				for _, arg := range args {
					if arg == "-k" {
						t.Fatal("ordinary install forced a live restart", calls)
					}
				}
			}
		})
	}
}
func TestFailedUpgradeRestoresEntirePriorGenerationWithoutRewritingIt(t *testing.T) {
	f := newFixtureSupervisor(t, "v1")
	if _, err := f.s.DaemonInstall(context.Background()); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(f.options.DataDir, "bin")
	oldCurrent, _ := os.Readlink(filepath.Join(bin, "current"))
	oldDaemon, err := os.Stat(filepath.Join(bin, "ottod"))
	if err != nil {
		t.Fatal(err)
	}
	oldPlist, err := os.ReadFile(plistPath(f.options))
	if err != nil {
		t.Fatal(err)
	}
	for i := range f.options.Artifacts {
		artifact := &f.options.Artifacts[i]
		raw := []byte("v2 " + artifact.Path)
		if err = os.WriteFile(artifact.Source, raw, artifact.Mode); err != nil {
			t.Fatal(err)
		}
		artifact.SHA256 = digest(raw)
	}
	next, err := New(context.Background(), f.options)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close(context.Background())
	loaded := true
	next.commands = CommandRunnerFunc(func(_ context.Context, args ...string) (CommandResult, error) {
		switch args[0] {
		case "print":
			return CommandResult{Success: loaded}, nil
		case "bootout":
			loaded = false
		case "bootstrap":
			raw, e := os.ReadFile(plistPath(f.options))
			if e != nil {
				return CommandResult{}, e
			}
			if bytes.Contains(raw, []byte(next.set.id)) {
				return CommandResult{Stderr: "synthetic new-generation bootstrap failure"}, nil
			}
			loaded = true
		}
		return CommandResult{Success: true}, nil
	})
	if _, err = next.DaemonInstall(context.Background()); err == nil {
		t.Fatal("broken new generation reported success")
	}
	current, _ := os.Readlink(filepath.Join(bin, "current"))
	if current != oldCurrent {
		t.Fatal("rollback changed active version", current, oldCurrent)
	}
	restored, err := os.ReadFile(plistPath(f.options))
	if err != nil || !bytes.Equal(restored, oldPlist) {
		t.Fatal("old plist not restored", err)
	}
	after, err := os.Stat(filepath.Join(bin, "ottod"))
	if err != nil || !os.SameFile(oldDaemon, after) {
		t.Fatal("rollback rewrote preserved old executable", err)
	}
	for _, artifact := range []string{"ottod", "otto-sql-ast", "ui/index.html", "ui/assets/lazy.js"} {
		raw, err := os.ReadFile(filepath.Join(bin, "current", artifact))
		if err != nil || strings.Contains(string(raw), "v2") {
			t.Fatal("mixed rollback generation", artifact, string(raw), err)
		}
	}
	if _, err = os.Lstat(filepath.Join(bin, "ottod.prev")); !os.IsNotExist(err) {
		t.Fatal("failed upgrade damaged prior previous-state", err)
	}
	if _, err = os.Stat(filepath.Join(bin, "versions", next.set.id)); err != nil {
		t.Fatal("failed generation was deleted without approval", err)
	}
	if !loaded {
		t.Fatal("prior launchd generation was not bootstrapped")
	}
}
func TestRestartUsesForceOnlyForExplicitLoadedRestart(t *testing.T) {
	f := newFixtureSupervisor(t, "v1")
	var calls [][]string
	f.s.commands = CommandRunnerFunc(func(_ context.Context, args ...string) (CommandResult, error) {
		calls = append(calls, append([]string(nil), args...))
		return CommandResult{Success: true}, nil
	})
	detail, err := f.s.DaemonRestart(context.Background())
	if err != nil || detail != "restarted" {
		t.Fatal(detail, err)
	}
	if len(calls) != 2 || strings.Join(calls[1], " ") != "kickstart -k "+f.s.target() {
		t.Fatal(calls)
	}
}
func TestCloseDeadlineDoesNotClaimHeldCommandJoined(t *testing.T) {
	f := newFixtureSupervisor(t, "v1")
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	f.s.commands = CommandRunnerFunc(func(ctx context.Context, args ...string) (CommandResult, error) {
		if args[0] == "print" {
			close(entered)
			<-release
			return CommandResult{}, ctx.Err()
		}
		return CommandResult{Success: true}, nil
	})
	finished := make(chan error, 1)
	go func() { _, err := f.s.DaemonRestart(context.Background()); finished <- err }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("captured command not entered")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err := f.s.Close(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("Close invented a joined result", err)
	}
	unblock()
	if err := f.s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-finished:
	default:
		t.Fatal("held command survived final Close")
	}
}

var _ bridge.DaemonService = (*Service)(nil)
