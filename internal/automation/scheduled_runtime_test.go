//go:build automation_runtime

package automation

// Coordinator-only owned process fixtures. Every executable, HOME, state,
// workspace and artifact is private; no installed provider/profile is queried.
import (
	"context"
	"os"
	"otto/internal/agentrun"
	"otto/internal/events"
	"otto/internal/meta"
	"otto/internal/notifications"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func actualScheduledFixture(t *testing.T) (*ScheduledService, ScheduledOptions) {
	t.Helper()
	repo, store := scheduledFixture(t)
	home, data, work := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv("TMPDIR", t.TempDir())
	_, e := store.Writer.Exec(`INSERT INTO users(id,username,password_hash,created_at) VALUES('owner','private','none','2026-01-01T00:00:00Z')`)
	must(t, e)
	script := filepath.Join(t.TempDir(), "private-scheduled-agent")
	diag := filepath.Join(home, "private-input.log")
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
	// As source, watcher None means default JSON-containing artifact validation,
	// NOT accepting any Markdown. Include a complete [] in this Markdown report.
	body := "#!/bin/sh\ndiag=" + quote(diag) + "\n" + `
printf 'private scheduled ready\n'
hang=0
while IFS= read -r line; do
 printf 'READ <%s>\n' "$line" >> "$diag"
 case "$line" in *AUTOMATION_HANG*) hang=1 ;; esac
 case "$line" in
 *'The atomic rename is your LAST action'*)
  path=${line#*absolute final path }
  path=${path%%, replacing*}
  printf 'PATH <%s>\n' "$path" >> "$diag"
  while [ "$hang" = 1 ]; do /bin/sleep 0.05; done
  printf '# Private report\n\nSynthetic task completed\n---\n\nDetails: []\n' > "$path.tmp"
  /bin/mv "$path.tmp" "$path"
  printf 'private report published\n'
 ;;
 esac
done
`
	must(t, os.WriteFile(script, []byte(body), 0700))
	registry := meta.NewRegistry(map[string]meta.ProviderOverride{"fixture": {Cmd: script, Args: []string{"fresh", "{sid}"}, ResumeArgs: []string{"resume", "{sid}"}}}, meta.Host{LookupEnv: func(k string) (string, bool) {
		if k == "HOME" {
			return home, true
		}
		if k == "PATH" {
			return "/usr/bin:/bin", true
		}
		return "", false
	}, ResolvesOnPath: func(string) bool { return false }})
	bus, e := events.NewBus(256)
	must(t, e)
	manager := sessionmanager.New(sessionsrepo.New(store), bus, registry, sessionmanager.Options{Home: home, DataDir: data, Isolated: true})
	runs := agentrun.NewService(manager)
	providers, e := providerresolve.New(store, registry)
	must(t, e)
	noticeRepo, e := notifications.New(store)
	must(t, e)
	noticeService, e := notifications.NewService(noticeRepo, bus)
	must(t, e)
	notices, e := NewRunNotices(context.Background(), RunNoticeOptions{Store: store, Notifications: noticeService, Events: bus})
	must(t, e)
	t.Cleanup(notices.Close)
	o := ScheduledOptions{Notices: notices, Tasks: repo, Manager: manager, Runs: runs, Providers: providers, Trust: sessionmanager.NewTrustStore(home), Workspaces: workspaces.New(store), Events: bus, DataDir: data}
	s, e := NewScheduledService(context.Background(), o)
	must(t, e)
	_, e = store.Writer.Exec(`UPDATE workspaces SET root_path=? WHERE id='ws'`, work)
	must(t, e)
	t.Cleanup(func() {
		if t.Failed() {
			if b, e := os.ReadFile(diag); e == nil {
				if len(b) > 5000 {
					b = b[len(b)-5000:]
				}
				t.Logf("owned fixture input tail %q", b)
			}
		}
		s.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		must(t, runs.Close(ctx))
		_, e := manager.ShutdownAll(ctx)
		must(t, e)
		bus.Close()
	})
	return s, o
}
func TestScheduledRuntimeActualAgentReportAndManualCursor(t *testing.T) {
	s, o := actualScheduledFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	input := DefaultScheduledTask("ws", "private task")
	input.Provider = "fixture"
	input.CreatedBy = pointer("owner")
	input.Prompt = "write the synthetic report"
	v, e := o.Tasks.Create(ctx, input)
	must(t, e)
	run, e := s.SpawnRun(ctx, v, "manual")
	must(t, e)
	for {
		got, e := o.Tasks.GetRun(ctx, run.ID)
		must(t, e)
		if got.Status != "running" {
			if got.Status != "ok" || got.SessionID == nil || got.ReportPath == nil || got.ReportHash == nil || got.Attempts != 1 {
				t.Fatal(got)
			}
			b, e := os.ReadFile(*got.ReportPath)
			must(t, e)
			if !strings.Contains(string(b), "Synthetic task completed") {
				t.Fatal(string(b))
			}
			if o.Manager.LiveHandle(*got.SessionID) == nil {
				t.Fatal("source successful session lost")
			}
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
	row, e := o.Tasks.Get(ctx, v.ID)
	must(t, e)
	if row.LastRunAt != nil || row.LastStatus == nil || *row.LastStatus != "ok" {
		t.Fatal(row)
	}
}
func TestScheduledRuntimeActualStopKillsStartedAgent(t *testing.T) {
	s, o := actualScheduledFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	input := DefaultScheduledTask("ws", "private cancellation")
	input.Provider = "fixture"
	input.CreatedBy = pointer("owner")
	input.Prompt = "AUTOMATION_HANG"
	v, e := o.Tasks.Create(ctx, input)
	must(t, e)
	run, e := s.SpawnRun(ctx, v, "manual")
	must(t, e)
	var sid string
	for {
		got, e := o.Tasks.GetRun(ctx, run.ID)
		must(t, e)
		if got.SessionID != nil && o.Manager.LiveHandle(*got.SessionID) != nil {
			sid = *got.SessionID
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
	if !s.CancelRun(run.ID) {
		t.Fatal("run not stoppable")
	}
	s.Close()
	got, e := o.Tasks.GetRun(context.Background(), run.ID)
	must(t, e)
	if got.Status != "canceled" || got.SessionID == nil || *got.SessionID != sid || o.Manager.LiveHandle(sid) != nil {
		t.Fatal(got)
	}
}

func TestScheduledRuntimeActualShellFailureRetainsBothStreams(t *testing.T) {
	s, o := actualScheduledFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	input := DefaultScheduledTask("ws", "private shell failure")
	input.Provider = "shell"
	input.Prompt = "printf 'private stdout'; printf 'private stderr' >&2; exit 7"
	v, e := o.Tasks.Create(ctx, input)
	must(t, e)
	run, e := s.SpawnRun(ctx, v, "manual")
	must(t, e)
	for {
		row, e := o.Tasks.GetRun(ctx, run.ID)
		must(t, e)
		if row.Status != "running" {
			if row.Status != "error" || row.Error == nil || !strings.Contains(*row.Error, "exited with 7") || row.ReportPath == nil || row.SessionID != nil {
				t.Fatal(row)
			}
			body, e := os.ReadFile(*row.ReportPath)
			must(t, e)
			if !strings.Contains(string(body), "private stdout") || !strings.Contains(string(body), "private stderr") {
				t.Fatal(string(body))
			}
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
}
func TestScheduledRuntimeActualShellTimeoutKillsDescendantsAndJoins(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "must-not-be-written")
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
	command := "(/bin/sleep 2; printf leaked > " + quote(marker) + ") & wait"
	start := time.Now()
	_, e := runShellOnce(context.Background(), command, dir, 100*time.Millisecond, nil)
	if e == nil || !strings.Contains(e.Error(), "timed out") || time.Since(start) > time.Second {
		t.Fatal(e, time.Since(start))
	}
	time.Sleep(2200 * time.Millisecond)
	if _, e = os.Stat(marker); !os.IsNotExist(e) {
		t.Fatal("descendant survived owned group cleanup", e)
	}
}
func TestScheduledRuntimeActualBothPipesBoundedAndDrained(t *testing.T) {
	dir := t.TempDir()
	out, e := runShellOnce(context.Background(), "/usr/bin/head -c 3145728 /dev/zero; /usr/bin/head -c 3145728 /dev/zero >&2; printf done > completed", dir, 10*time.Second, nil)
	must(t, e)
	if !out.Success || len(out.Stdout) > streamBytes+256 || len(out.Stderr) > streamBytes+256 || !strings.Contains(string(out.Stdout), "bytes omitted") || !strings.Contains(string(out.Stderr), "bytes omitted") {
		t.Fatal(out.Success, len(out.Stdout), len(out.Stderr))
	}
	body, e := os.ReadFile(filepath.Join(dir, "completed"))
	must(t, e)
	if string(body) != "done" {
		t.Fatal(string(body))
	}
}
