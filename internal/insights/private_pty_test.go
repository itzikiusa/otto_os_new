package insights

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/settings"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// This helper runs only inside the coordinator-owned private test executable.
// It receives actual terminal paste, then writes the source completion handshake.
func TestInsightsPrivateProviderProcess(t *testing.T) {
	if os.Getenv("OTTO_INSIGHTS_PRIVATE_PROVIDER") != "1" {
		return
	}
	cwd, e := os.Getwd()
	if e != nil {
		t.Fatal(e)
	}
	privateProviderNote(cwd, "started", 0)
	restore, e := privateRawTerminal(int(os.Stdin.Fd()))
	if e != nil {
		t.Fatal("private provider requires actual raw PTY", e)
	}
	defer restore()
	privateProviderNote(cwd, "raw-terminal", 0)
	fmt.Print("\x1b[?2004hInsights private fixture ready > ")
	privateProviderNote(cwd, "ready-written", 0)
	reader := bufio.NewReader(os.Stdin)
	text, e := readPrivatePaste(reader, os.Stdout)
	if e != nil {
		t.Fatal("private raw TUI paste/Enter", e)
	}
	if !strings.Contains(text, "Never write directly to the final manifest.") {
		t.Fatal("incomplete source completion instructions")
	}
	for {
		privateProviderNote(cwd, "completion-instructions-read", len(text))
		if e := os.WriteFile(filepath.Join(cwd, "received-prompt.txt"), []byte(text), 0600); e != nil {
			t.Fatal(e)
		}
		if os.Getenv("OTTO_INSIGHTS_PRIVATE_MODE") == "wait" {
			for {
				if _, e := reader.ReadString('\n'); e != nil {
					return
				}
			}
		}
		matches, e := filepath.Glob(filepath.Join(cwd, "daily/completion-daily-20261010_20261010.json"))
		if e != nil || len(matches) != 1 {
			t.Fatal("pending manifest", matches, e)
		}
		raw, e := os.ReadFile(matches[0])
		if e != nil {
			t.Fatal(e)
		}
		var m struct {
			RunID string `json:"run_id"`
		}
		if e := json.Unmarshal(raw, &m); e != nil || m.RunID == "" {
			t.Fatal("real run identity absent", e)
		}
		stem := "daily-20261010_20261010"
		for _, f := range []struct{ name, body string }{{"report-" + stem + ".html", "<html>private actual report</html>"}, {"summary-" + stem + ".md", "Actions"}, {"metrics-" + stem + ".json", "{}"}} {
			if e := os.WriteFile(filepath.Join(cwd, "daily", f.name), []byte(f.body), 0600); e != nil {
				t.Fatal(e)
			}
		}
		if e := os.WriteFile(filepath.Join(cwd, "index.json"), []byte(`{"series":[{"period_key":"daily:20261010_20261010"}],"action_ledger":[]}`), 0600); e != nil {
			t.Fatal(e)
		}
		completion, _ := json.Marshal(map[string]any{"run_id": m.RunID, "complete": true})
		if e := os.WriteFile(matches[0]+".tmp", completion, 0600); e != nil {
			t.Fatal(e)
		}
		if e := os.Rename(matches[0]+".tmp", matches[0]); e != nil {
			t.Fatal(e)
		}
		fmt.Println("report artifacts closed")
		for {
			if _, e := reader.ReadString('\n'); e != nil {
				return
			}
		}
	}
}

// Notes contain only fixture protocol phases/counts, never environment or prompts.
func privateProviderNote(dir, phase string, bytes int) {
	f, e := os.OpenFile(filepath.Join(dir, "private-provider-notes.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		fmt.Fprintln(os.Stderr, "private fixture notes:", e)
		return
	}
	defer f.Close()
	_ = json.NewEncoder(f).Encode(struct {
		Phase string `json:"phase"`
		Bytes int    `json:"bytes"`
	}{phase, bytes})
}
func privatePTYDiagnostics(t *testing.T, f *serviceFixture, id string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	row, e := f.manager.Get(ctx, id)
	t.Logf("private session provider=%q status=%q archived=%t cwd=%q error=%v", row.Provider, row.Status, row.Archived, row.CWD, e)
	spec, e := f.providers.BuildSpec(row.Provider, id, row.CWD, false)
	t.Logf("private registry program=%q args=%q cwd=%v resume=%t model=%t error=%v", spec.Program, spec.Args, spec.Cwd, f.providers.SupportsResume(row.Provider), f.providers.SupportsModel(row.Provider), e)
	t.Logf("private CaptureScreen=%+v", f.manager.CaptureScreen(id))
	if h := f.manager.LiveHandle(id); h != nil {
		raw := h.Scrollback(400)
		if len(raw) > 16384 {
			raw = raw[len(raw)-16384:]
		}
		t.Logf("private PTY pid=%d exited=%t last_output=%s raw=%q", h.PID(), h.HasExited(), h.LastOutputAt(), raw)
		if h.HasExited() {
			code, e := h.Wait(ctx)
			t.Logf("private child exit_code=%d error=%v", code, e)
		}
	}
	for _, name := range []string{"private-provider-notes.jsonl", "received-prompt.txt"} {
		raw, e := os.ReadFile(filepath.Join(f.s.Directory(), name))
		if name == "received-prompt.txt" {
			t.Logf("private received_prompt_bytes=%d error=%v", len(raw), e)
		} else {
			t.Logf("private helper notes=%s error=%v", raw, e)
		}
	}
}
func privatePTYFixture(t *testing.T, mode string) *serviceFixture {
	t.Helper()
	if os.Getenv("OTTO_INSIGHTS_TEST_PRIVATE_PTY") != "1" {
		t.Skip("coordinator-only actual private PTY fixture")
	}
	f := newFixture(t)
	binary, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	script := filepath.Join(t.TempDir(), "insights-private-provider")
	body := "#!/bin/sh\nexport OTTO_INSIGHTS_PRIVATE_PROVIDER=1\nexport OTTO_INSIGHTS_PRIVATE_MODE='" + mode + "'\nexec '" + strings.ReplaceAll(binary, "'", "'\\''") + "' -test.run='^TestInsightsPrivateProviderProcess$'\n"
	if e := os.WriteFile(script, []byte(body), 0700); e != nil {
		t.Fatal(e)
	}
	f.providers.SetSkipPermissions(false, map[string]meta.ProviderOverride{"insights-test": {Cmd: script, Args: []string{}}})
	u, e := identity.New(f.store).Create(context.Background(), "owner", "unused", "Owner", true)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = workspaces.New(f.store).Create(context.Background(), "Reports", t.TempDir(), u.ID); e != nil {
		t.Fatal(e)
	}
	path, _ := f.library.SkillPath("insights")
	put(t, path, "# Private insights skill")
	if e := settings.New(f.store).Put(context.Background(), settings.DefaultProviderKey, json.RawMessage(`"insights-test"`)); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if e := f.s.Close(ctx); e != nil {
			t.Error(e)
		}
		if _, _, e := f.manager.ShutdownForRestart(ctx); e != nil {
			t.Error(e)
		}
	})
	return f
}
func TestCoordinatorManualAndScheduledRunsLaunchAllowedReportDirectory(t *testing.T) {
	for _, mode := range []RunMode{Manual, Scheduled} {
		t.Run(fmt.Sprint(mode), func(t *testing.T) {
			f := privatePTYFixture(t, "complete")
			if _, err := os.Stat(f.s.Directory()); !os.IsNotExist(err) {
				t.Fatal("first run must create report directory", err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			id, e := f.s.Run(ctx, Day, 1, date(2026, 10, 11), mode)
			if e != nil || id == nil {
				t.Fatal("report launch through real manager cwd boundary", id, e)
			}
			row, e := f.manager.Get(ctx, *id)
			if e != nil || row.CWD != f.s.Directory() {
				t.Fatal(row, e)
			}
			if info, e := os.Stat(f.s.Directory()); e != nil || !info.IsDir() {
				t.Fatal(e)
			}
			deadline := time.Now().Add(10 * time.Second)
			for !runCompleted(f.s.Directory(), ActiveRun{RunID: *id, ReportKey: "daily:20261010_20261010"}) && time.Now().Before(deadline) {
				time.Sleep(5 * time.Millisecond)
			}
			if !runCompleted(f.s.Directory(), ActiveRun{RunID: *id, ReportKey: "daily:20261010_20261010"}) {
				privatePTYDiagnostics(t, f, *id)
				t.Fatal("actual provider did not receive prompt/complete source handshake")
			}
			prompt, e := os.ReadFile(filepath.Join(f.s.Directory(), "received-prompt.txt"))
			if e != nil || !strings.Contains(string(prompt), "--as-of 2026-10-11") || !strings.Contains(string(prompt), f.s.Directory()) {
				t.Fatal(string(prompt), e)
			}
			var metadata map[string]any
			json.Unmarshal(row.Meta, &metadata)
			if metadata["source"] != "insights" {
				t.Fatal(metadata)
			}
			if _, e := os.Stat(filepath.Join(f.s.Directory(), "daily/completion-daily-20261010_20261010.json")); e != nil {
				t.Fatal(e)
			}
			if e := f.s.Close(ctx); e != nil {
				t.Fatal(e)
			}
			row, e = f.manager.Get(ctx, *id)
			if e != nil || !row.Archived {
				t.Fatal("owned watcher/session outlived Close", row, e)
			}
		})
	}
}
func TestCoordinatorRealRunAttachesThenCancelFencesCatchUp(t *testing.T) {
	f := privatePTYFixture(t, "wait")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	id, e := f.s.Run(ctx, Day, 1, date(2026, 10, 11), Manual)
	if e != nil || id == nil {
		t.Fatal(id, e)
	}
	again, e := f.s.Run(ctx, Day, 1, date(2026, 10, 11), Manual)
	if e != nil || again == nil || *again != *id || f.manager.LiveCount() != 1 {
		t.Fatal("duplicate active period", again, e)
	}
	if e := f.s.Cancel(ctx, *id); e != nil {
		t.Fatal(e)
	}
	row, e := f.manager.Get(ctx, *id)
	if e != nil || !row.Archived {
		t.Fatal(row, e)
	}
	if catchUpAllowed(f.s.Directory(), "daily:20261010_20261010") {
		t.Fatal("Stop allowed auto retry")
	}
}
