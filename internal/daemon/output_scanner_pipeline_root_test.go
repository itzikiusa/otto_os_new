//go:build darwin && otto_output_scanner_pipeline

package daemon

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/events"
	"otto/internal/notifications"
	"otto/internal/pty"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/settings"
	"otto/internal/workspaces"
)

// This file is excluded from ordinary gates. Root explicitly opts into both
// the build tag and runtime flag before any private PTY/process is created.
// The fixture executable is this test binary via a private /bin/sh wrapper and
// /bin/stty. Actual manager trust/context/PTY hooks remain enabled in private
// roots; no installed provider, listener, real profile, Keychain or remote is selected.
func TestCoordinatorOutputScannerActualAppPTYPipeline(t *testing.T) {
	if os.Getenv("OTTO_OUTPUT_SCANNER_PRIVATE_PTY") != "1" {
		t.Skip("root-only owned fake CLI / actual PTY pipeline")
	}
	for _, tc := range []struct{ provider, want, finish string }{
		{"claude", "1\r", "exit"}, {"codex", "\r", "restart"}, {"agy", "\r", "close"}, {"grok", "y\r", "exit"}, {"shell", "", "close"},
	} {
		t.Run(tc.provider+"-"+tc.finish, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			store, e := featureFixtureStore(ctx, t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			options := privateFixtureBootOptions(t)
			options.Environment = []string{}
			options.apiOrigin = "http://127.0.0.1:65535"
			options.Secrets = secrets.NewFileStore(t.TempDir())
			app, e := newApplication(ctx, store, options)
			if e != nil {
				store.Close()
				t.Fatal(e)
			}
			t.Cleanup(func() { app.Close(); store.Close() })
			f := &bootFixture{app, store, options}
			owner, token := seedAccount(t, f, "scanner-owned-user", true)
			workspace, e := workspaces.New(store).Create(ctx, "Private scanner pipeline", t.TempDir(), owner.ID)
			if e != nil {
				t.Fatal(e)
			}
			// Owned children must be retired during this fixture's Close, irrespective
			// of any ambient user's persistence preference. This DB is private.
			if e = settings.New(store).Put(ctx, "session_persistence", json.RawMessage(`false`)); e != nil {
				t.Fatal(e)
			}
			subscription := app.eventBus.Subscribe()
			defer subscription.Close()
			first := newScannerPTYCycle(t, tc.provider)
			cycles := []*scannerPTYCycle{first}
			spec := first.spec
			title := "Private scanner CLI"
			row, e := app.sessions.Create(ctx, workspace, owner.ID, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &tc.provider, Title: &title, Meta: json.RawMessage(`{"read_only":false}`)}, &spec)
			if e != nil {
				t.Fatal(e)
			}
			handle := app.sessions.LiveHandle(row.ID)
			if handle == nil {
				t.Fatal("actual Manager did not publish PTY")
			}
			firstCycleAt := time.Now()
			runScannerPTYCycle(t, ctx, f, token, row.ID, tc.provider, tc.want, first, handle, 1)
			if tc.finish == "restart" {
				second := newScannerPTYCycle(t, tc.provider)
				cycles = append(cycles, second)
				original := handle
				spec = second.spec
				resumed, e := app.sessions.Restart(ctx, row.ID, &spec)
				if e != nil {
					t.Fatal(e)
				}
				handle = app.sessions.LiveHandle(row.ID)
				if resumed.ID != row.ID || handle == nil || handle == original {
					t.Fatal("restart failed to replace owned incarnation")
				}
				runScannerPTYCycle(t, ctx, f, token, row.ID, tc.provider, tc.want, second, handle, 2)
				if elapsed := time.Since(firstCycleAt); elapsed >= 5*time.Second {
					t.Fatal("restart probe did not exercise source five-second debounce window", elapsed)
				}
				// A second incarnation within five seconds proves stream-local debounce
				// reset, while the actual repository still de-duplicates its global notice.
				assertScannerNotice(t, ctx, f, token, row.ID, tc.provider, 1)
				second.signal(t, "finish")
				scannerPTYWait(t, ctx, "restarted child exit", func() bool { return !app.sessions.IsLive(row.ID) })
				if _, e = original.Wait(ctx); e != nil {
					t.Fatal("retired child not joined", e)
				}
			} else if tc.finish == "exit" {
				first.signal(t, "finish")
				scannerPTYWait(t, ctx, "natural child exit", func() bool { return !app.sessions.IsLive(row.ID) })
				settled, e := app.sessions.Get(ctx, row.ID)
				if e != nil || settled.Status != sessionmodel.Exited {
					t.Fatal(settled, e)
				}
			}
			if tc.provider != "shell" {
				scannerPTYWait(t, ctx, "real notification event", func() bool {
					readCtx, done := context.WithTimeout(ctx, 30*time.Millisecond)
					defer done()
					for {
						event, e := subscription.Recv(readCtx)
						if e != nil {
							return false
						}
						if notice, ok := event.(events.Notification); ok && notice.Notice.SourceKey != nil && *notice.Notice.SourceKey == "session_auth:"+row.ID {
							return notice.UserID == nil
						}
					}
				})
			}
			var beforeNotices, beforeTrails int
			if e = store.Reader.QueryRowContext(ctx, `SELECT count(*) FROM notifications WHERE source_key=?`, "session_auth:"+row.ID).Scan(&beforeNotices); e != nil {
				t.Fatal(e)
			}
			if e = store.Reader.QueryRowContext(ctx, `SELECT count(*) FROM agent_trail WHERE session_id=? AND summary LIKE 'Auto-approved trust/permission prompt%'`, row.ID).Scan(&beforeTrails); e != nil {
				t.Fatal(e)
			}
			app.Close()
			if _, e = handle.Wait(ctx); e != nil {
				t.Fatal("Close returned before owned PTY joined", e)
			}
			if app.sessions.LiveCount() != 0 {
				t.Fatal("Close retained live owned child")
			}
			if e = store.Reader.PingContext(ctx); e != nil {
				t.Fatal("borrowed Store closed", e)
			}
			if _, e = app.sessions.Create(ctx, workspace, owner.ID, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &tc.provider}, &spec); e == nil {
				t.Fatal("late Create admitted after permanent Close")
			}
			var afterNotices, afterTrails int
			if e = store.Reader.QueryRowContext(ctx, `SELECT count(*) FROM notifications WHERE source_key=?`, "session_auth:"+row.ID).Scan(&afterNotices); e != nil {
				t.Fatal(e)
			}
			if e = store.Reader.QueryRowContext(ctx, `SELECT count(*) FROM agent_trail WHERE session_id=? AND summary LIKE 'Auto-approved trust/permission prompt%'`, row.ID).Scan(&afterTrails); e != nil {
				t.Fatal(e)
			}
			if beforeNotices != afterNotices || beforeTrails != afterTrails {
				t.Fatal("Close/late request changed settled scanner state", beforeNotices, afterNotices, beforeTrails, afterTrails)
			}
			for _, cycle := range cycles {
				for _, name := range []string{"unexpected-input", "extra-input"} {
					if raw, e := os.ReadFile(filepath.Join(cycle.dir, name)); e == nil {
						t.Fatalf("owned child received unexpected stdin (%s): %x", name, raw)
					}
				}
			}
		})
	}
}

type scannerPTYCycle struct {
	dir  string
	spec pty.CommandSpec
}

func newScannerPTYCycle(t *testing.T, provider string) *scannerPTYCycle {
	t.Helper()
	dir := t.TempDir()
	executable, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'" }
	wrapper := filepath.Join(dir, "owned fake CLI")
	script := "#!/bin/sh\nexport OTTO_OUTPUT_SCANNER_PRIVATE_PTY=1\nexport OTTO_OUTPUT_SCANNER_CHILD=1\nexport OTTO_OUTPUT_SCANNER_DIR=" + quote(dir) + "\nexport OTTO_OUTPUT_SCANNER_PROVIDER=" + quote(provider) + "\nexport GORACE=atexit_sleep_ms=0\nexec " + quote(executable) + " -test.run='^TestRootPrivateOutputScannerPTYChild$'\n"
	if e = os.WriteFile(wrapper, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(dir, "owned-fixture"), []byte("output-scanner-actual-pty-v1"), 0600); e != nil {
		t.Fatal(e)
	}
	return &scannerPTYCycle{dir: dir, spec: pty.CommandSpec{Program: wrapper, Env: [][2]string{{"HOME", t.TempDir()}, {"PATH", "/usr/bin:/bin"}}}}
}
func (c *scannerPTYCycle) signal(t *testing.T, name string) {
	t.Helper()
	if e := os.WriteFile(filepath.Join(c.dir, name), []byte("1"), 0600); e != nil {
		t.Fatal(e)
	}
}
func scannerPTYWait(t *testing.T, ctx context.Context, what string, predicate func() bool) {
	t.Helper()
	for {
		if predicate() {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal(what, ctx.Err())
			return
		case <-time.After(10 * time.Millisecond):
		}
	}
}
func scannerPTYOutput(t *testing.T, ctx context.Context, receiver *pty.OutputSubscription, needle string) {
	t.Helper()
	var tail string
	for {
		chunk, e := receiver.Recv(ctx)
		if e != nil {
			var lag *pty.LaggedError
			if errors.As(e, &lag) {
				continue
			}
			t.Fatal("missing private PTY output", needle, e, tail)
		}
		tail += string(chunk)
		if strings.Contains(tail, needle) {
			return
		}
		if len(tail) > 8192 {
			tail = tail[len(tail)-8192:]
		}
	}
}
func runScannerPTYCycle(t *testing.T, ctx context.Context, f *bootFixture, token, id, provider, want string, cycle *scannerPTYCycle, handle *pty.Handle, wantTrails int) {
	t.Helper()
	output := handle.Subscribe()
	defer output.Close()
	scannerPTYWait(t, ctx, "private child raw mode", func() bool { _, e := os.Stat(filepath.Join(cycle.dir, "ready")); return e == nil })
	cycle.signal(t, "start")
	// The second half is not released until a distinct real PTY chunk containing
	// the first half has reached this independently subscribed receiver.
	scannerPTYOutput(t, ctx, output, "Do you trust the fi")
	cycle.signal(t, "trust-second-half")
	if provider != "shell" {
		var received struct {
			KeysHex string `json:"keys_hex"`
			PID     int    `json:"pid"`
		}
		scannerPTYWait(t, ctx, "actual child received approval", func() bool {
			raw, e := os.ReadFile(filepath.Join(cycle.dir, "received.json"))
			return e == nil && json.Unmarshal(raw, &received) == nil
		})
		if received.KeysHex != hex.EncodeToString([]byte(want)) || received.PID <= 0 || received.PID != handle.PID() {
			t.Fatal("source exact approval bytes not received by actual child", received, want)
		}
	}
	scannerPTYOutput(t, ctx, output, "you are not log")
	cycle.signal(t, "auth-second-half")
	scannerPTYWait(t, ctx, "child completed split output", func() bool { _, e := os.Stat(filepath.Join(cycle.dir, "emitted")); return e == nil })
	if provider == "shell" {
		// Child's raw stdin reader itself confirms the bounded no-input window.
		// Any synthetic bytes create a durable artifact checked before/after Close.
		scannerPTYWait(t, ctx, "shell child observed no synthetic input", func() bool {
			if raw, e := os.ReadFile(filepath.Join(cycle.dir, "unexpected-input")); e == nil {
				t.Fatalf("shell received synthetic bytes %x", raw)
			}
			_, e := os.Stat(filepath.Join(cycle.dir, "no-input-observed"))
			return e == nil
		})
		var count int
		if e := f.store.Reader.QueryRowContext(ctx, `SELECT count(*) FROM agent_trail WHERE session_id=? AND summary LIKE 'Auto-approved trust/permission prompt%'`, id).Scan(&count); e != nil || count != 0 {
			t.Fatal("shell approval trail", count, e)
		}
		if e := f.store.Reader.QueryRowContext(ctx, `SELECT count(*) FROM notifications WHERE source_key=?`, "session_auth:"+id).Scan(&count); e != nil || count != 0 {
			t.Fatal("shell reauth notice", count, e)
		}
		return
	}
	summary := "Auto-approved trust/permission prompt for " + provider
	scannerPTYWait(t, ctx, "actual approval trail persist", func() bool {
		var count int
		e := f.store.Reader.QueryRowContext(ctx, `SELECT count(*) FROM agent_trail WHERE session_id=? AND source='otto' AND kind='session' AND level='info' AND summary=?`, id, summary).Scan(&count)
		return e == nil && count == wantTrails
	})
	assertScannerNotice(t, ctx, f, token, id, provider, 1)
}
func assertScannerNotice(t *testing.T, ctx context.Context, f *bootFixture, token, id, provider string, want int) {
	t.Helper()
	var count int
	scannerPTYWait(t, ctx, "actual global reauth notice persist", func() bool {
		e := f.store.Reader.QueryRowContext(ctx, `SELECT count(*) FROM notifications WHERE source_key=?`, "session_auth:"+id).Scan(&count)
		return e == nil && count == want
	})
	repo, e := notifications.New(f.store)
	if e != nil {
		t.Fatal(e)
	}
	rows, e := repo.List(ctx, 100, notifications.Access{})
	if e != nil {
		t.Fatal(e)
	}
	display := provider
	switch provider {
	case "claude":
		display = "Claude"
	case "codex":
		display = "Codex"
	}
	found := false
	for _, row := range rows {
		if row.SourceKey != nil && *row.SourceKey == "session_auth:"+id {
			found = true
			if row.Kind != events.NoticeKindCredential || row.Severity != events.NoticeSeverityError || row.Title != display+": re-authentication required" || row.Body != "An agent session detected a re-authentication prompt. Re-authenticate "+display+" to continue." || row.Action == nil || row.Action.Kind != events.NoticeActionReauth || row.Action.Target != provider {
				t.Fatal("source notice envelope", row)
			}
		}
	}
	if !found {
		t.Fatal("source notice absent")
	}
	var user *string
	if e = f.store.Reader.QueryRowContext(ctx, `SELECT user_id FROM notifications WHERE source_key=?`, "session_auth:"+id).Scan(&user); e != nil || user != nil {
		t.Fatal("notice should be global", user, e)
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/notifications", "", token, nil), 200)
}

// This helper is entered ONLY by the owned wrapper with two explicit flags.
// Parent file gates guarantee both trust and auth phrases cross real chunks.
func TestRootPrivateOutputScannerPTYChild(t *testing.T) {
	if os.Getenv("OTTO_OUTPUT_SCANNER_PRIVATE_PTY") != "1" || os.Getenv("OTTO_OUTPUT_SCANNER_CHILD") != "1" {
		return
	}
	dir := os.Getenv("OTTO_OUTPUT_SCANNER_DIR")
	provider := os.Getenv("OTTO_OUTPUT_SCANNER_PROVIDER")
	marker, e := os.ReadFile(filepath.Join(dir, "owned-fixture"))
	if e != nil || string(marker) != "output-scanner-actual-pty-v1" || !filepath.IsAbs(dir) {
		t.Fatal("missing explicit owned child fixture")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	write := func(name string, b []byte) {
		if e := os.WriteFile(filepath.Join(dir, name), b, 0600); e != nil {
			t.Fatal(e)
		}
	}
	wait := func(name string) {
		scannerPTYWait(t, ctx, "child gate "+name, func() bool { _, e := os.Stat(filepath.Join(dir, name)); return e == nil })
	}
	raw := exec.Command("/bin/stty", "raw", "-echo")
	raw.Stdin = os.Stdin
	raw.Stdout = os.Stdout
	raw.Stderr = os.Stderr
	if e := raw.Run(); e != nil {
		t.Fatal(e)
	}
	write("ready", []byte("1"))
	wait("start")
	fmt.Print("Do you trust the fi")
	wait("trust-second-half")
	fmt.Print("les in this folder?\n")
	var shellInput chan []byte
	if provider == "shell" {
		shellInput = make(chan []byte, 1)
		go func() {
			one := make([]byte, 16)
			if n, _ := os.Stdin.Read(one); n > 0 {
				_ = os.WriteFile(filepath.Join(dir, "unexpected-input"), one[:n], 0600)
				shellInput <- append([]byte(nil), one[:n]...)
			}
		}()
	} else {
		want := 1
		if provider == "claude" || provider == "grok" {
			want = 2
		}
		type readResult struct {
			raw []byte
			err error
		}
		done := make(chan readResult, 1)
		go func() { raw := make([]byte, want); _, e := io.ReadFull(os.Stdin, raw); done <- readResult{raw, e} }()
		select {
		case result := <-done:
			if result.err != nil {
				t.Fatal(result.err)
			}
			encoded, _ := json.Marshal(map[string]any{"keys_hex": hex.EncodeToString(result.raw), "pid": os.Getpid()})
			write("received.json", encoded)
			go func() {
				extra := make([]byte, 16)
				if n, _ := os.Stdin.Read(extra); n > 0 {
					_ = os.WriteFile(filepath.Join(dir, "extra-input"), extra[:n], 0600)
				}
			}()
		case <-ctx.Done():
			t.Fatal("actual child did not receive approval", ctx.Err())
		}
	}
	fmt.Print("you are not log")
	wait("auth-second-half")
	fmt.Print("ged in\n")
	write("emitted", []byte("1"))
	if provider == "shell" {
		select {
		case raw := <-shellInput:
			t.Fatalf("shell received synthetic bytes %x", raw)
		case <-time.After(500 * time.Millisecond):
			write("no-input-observed", []byte("1"))
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	wait("finish")
}
