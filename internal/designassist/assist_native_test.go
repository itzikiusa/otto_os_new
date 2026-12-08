//go:build design_assist_runtime

package designassist

// Root-only: actual managed PTYs execute an owned temporary shell fixture, never
// an installed/commercial provider. Every profile/path/row is private. Production
// still uses the concrete shared Manager/owned AgentRun; no callback returns a
// canned successful agent result.
import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/agentrun"
	"otto/internal/designhall"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
)

func nativeDesignFixture(t *testing.T) (*Runtime, Options, string) {
	t.Helper()
	if os.Getenv("OTTO_DESIGN_ASSIST_AGENT_NATIVE") != "1" {
		t.Skip("root-only private managed PTY fixture")
	}
	o := privateRuntimeOptions(t)
	seedAssistWorkspace(t, o)
	script := filepath.Join(t.TempDir(), "private-design-agent")
	diagnostic := filepath.Join(o.Home, "design-fixture-input.log")
	quote := func(v string) string { return "'" + strings.ReplaceAll(v, "'", "'\"'\"'") + "'" }
	body := "#!/bin/sh\ndiag=" + quote(diagnostic) + "\nexec 2>> \"$diag\"\nprintf 'START cwd=%s argv=%s\\n' \"$PWD\" \"$*\" >> \"$diag\"\n" + `
printf 'private design ready\n'
count=0
last_path=
hang=0
while IFS= read -r line; do
 printf 'READ <%s>\n' "$line" >> "$diag"
 case "$line" in *DESIGN_FIXTURE_HANG*) hang=1 ;; esac
 case "$line" in
 *'LAST OF ALL'*'path:'*)
  path=$(printf '%s' "$line" | /usr/bin/tr '\140' '\n' | /usr/bin/sed -n '2p')
  # A real TUI acknowledges a bracketed paste before submission. This shell
  # fixture consumes newline-delimited prompt bytes, so explicitly render the
  # same supported placeholder instead of relying on scrollback of a huge prompt.
  printf '[Pasted Content private design prompt]\n'
  # Verified SubmitPrompt may repaste after a missed echo. Replaying the same
  # result path is the same turn; a resumed new turn receives a new path.
  if [ "$path" = "$last_path" ]; then
   printf 'DUPLICATE path=%s\n' "$path" >> "$diag"
   continue
  fi
  last_path=$path
  count=$((count+1))
  printf 'MARKER count=%s hang=%s path=%s\n' "$count" "$hang" "$path" >> "$diag"
  printf '%s' "$count" > "$HOME/design-fixture-started"
  while [ "$hang" = 1 ] && [ ! -f "$HOME/design-fixture-release" ]; do /bin/sleep 0.05; done
  printf '<!doctype html><html><body><h1>native-%s</h1></body></html>' "$count" > design.html
  printf '[{"rule":"fixture-contrast","message":"Kept contrast."}]' > findings.json
  printf '{"refs":[],"why":"Private fixture authored this draft."}' > provenance.json
  printf 'Drafted native-%s.' "$count" > "$path.tmp"
  /bin/mv "$path.tmp" "$path"
  printf 'WROTE count=%s status=%s\n' "$count" "$?" >> "$diag"
  printf 'private design reply complete\n'
  hang=0
 ;;
 esac
done
`
	if e := os.WriteFile(script, []byte(body), 0700); e != nil {
		t.Fatal(e)
	}
	providers := meta.NewRegistry(map[string]meta.ProviderOverride{"fixture": {Cmd: script, Args: []string{"fresh", "{sid}"}, ResumeArgs: []string{"resume", "{sid}"}, ModelArgs: []string{"--model", "{model}"}}}, meta.Host{LookupEnv: func(k string) (string, bool) {
		switch k {
		case "HOME":
			return o.Home, true
		case "PATH":
			return "/usr/bin:/bin", true
		}
		return "", false
	}, ResolvesOnPath: func(string) bool { return false }})
	manager := sessionmanager.New(sessionsrepo.New(o.Store), o.Events, providers, sessionmanager.Options{Home: o.Home, DataDir: t.TempDir(), IngestBase: "http://127.0.0.1:1", Isolated: true})
	o.Manager = manager
	o.Runs = agentrun.NewService(manager)
	o.Providers = providers
	var e error
	o.Resolver, e = providerresolve.New(o.Store, providers)
	if e != nil {
		t.Fatal(e)
	}
	r, e := New(context.Background(), o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if t.Failed() {
			if b, e := os.ReadFile(diagnostic); e == nil {
				if len(b) > 8000 {
					b = b[len(b)-8000:]
				}
				t.Logf("private provider input tail: %q", b)
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if e := r.Close(ctx); e != nil {
			t.Error(e)
			return
		}
		if e := o.Runs.Close(ctx); e != nil {
			t.Error(e)
			return
		}
		if _, e := o.Manager.ShutdownAll(ctx); e != nil {
			t.Error(e)
		}
	})
	return r, o, diagnostic
}
func nativeWaitDesign(t *testing.T, ctx context.Context, r *Runtime, artifact, turnID string) Turn {
	t.Helper()
	var last Turn
	timer := time.NewTicker(50 * time.Millisecond)
	defer timer.Stop()
	for {
		turns, e := r.ListTurns(ctx, identity.User{ID: "u"}, artifact)
		if e != nil {
			t.Fatal(e)
		}
		for _, turn := range turns {
			if turn.TurnID == turnID {
				last = turn
				if turn.FinishedAt != nil {
					return turn
				}
			}
		}
		select {
		case <-ctx.Done():
			t.Fatalf("actual design turn did not finish: %+v (%v)", last, ctx.Err())
		case <-timer.C:
		}
	}
}
func nativeWaitMarker(t *testing.T, ctx context.Context, path string) {
	t.Helper()
	timer := time.NewTicker(20 * time.Millisecond)
	defer timer.Stop()
	for {
		if _, e := os.Stat(path); e == nil {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("actual provider marker missing: %s", path)
		case <-timer.C:
		}
	}
}
func TestDesignAssistActualManagedMainAndResume(t *testing.T) {
	r, o, _ := nativeDesignFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	a := graphArtifact(t, o.Design, "w", "Hero", "<p>base</p>")
	var sid string
	for i, want := range []string{"native-1", "native-2"} {
		turn, e := r.Start(ctx, identity.User{ID: "u"}, a.Artifact.ID, AssistRequest{Prompt: "Refine this private hero", Provider: ptr("fixture"), Model: ptr(" model-x ")})
		if e != nil {
			t.Fatal(e)
		}
		turn = nativeWaitDesign(t, ctx, r, a.Artifact.ID, turn.TurnID)
		if turn.Status != "done" || turn.SessionID == nil || turn.VersionID == nil || len(turn.Findings) != 1 || turn.Error != nil {
			t.Fatal(turn)
		}
		if i == 0 {
			sid = *turn.SessionID
		} else if *turn.SessionID != sid {
			t.Fatal("main did not resume", sid, turn)
		}
		fresh, e := o.Design.Store().RequireArtifact(ctx, a.Artifact.ID)
		if e != nil {
			t.Fatal(e)
		}
		_, b, e := o.Design.HeadContent(ctx, fresh)
		if e != nil || !strings.Contains(string(b), want) {
			t.Fatal(string(b), e)
		}
		if saved := StoredSession(fresh.Meta, "fixture"); saved == nil || *saved != sid {
			t.Fatal(string(fresh.Meta))
		}
	}
	var n int
	var raw string
	if e := o.Store.Reader.QueryRow(`SELECT count(*) FROM sessions`).Scan(&n); e != nil || n != 1 {
		t.Fatal(n, e)
	}
	if e := o.Store.Reader.QueryRow(`SELECT meta_json FROM sessions WHERE id=?`, sid).Scan(&raw); e != nil {
		t.Fatal(e)
	}
	var m map[string]any
	if e := json.Unmarshal([]byte(raw), &m); e != nil || m["source"] != "design_assist" || m["model"] != "model-x" {
		t.Fatal(m, e)
	}
	if !o.Manager.IsLive(sid) {
		t.Fatal("resumable successful actual session not live")
	}
}
func TestDesignAssistActualManagedConflictPreservesHuman(t *testing.T) {
	r, o, _ := nativeDesignFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	a := graphArtifact(t, o.Design, "w", "Hero", "<p>base</p>")
	turn, e := r.Start(ctx, identity.User{ID: "u"}, a.Artifact.ID, AssistRequest{Prompt: "DESIGN_FIXTURE_HANG then refine", Provider: ptr("fixture")})
	if e != nil {
		t.Fatal(e)
	}
	nativeWaitMarker(t, ctx, filepath.Join(o.Home, "design-fixture-started"))
	human, e := o.Design.CommitBytes(ctx, a.Artifact, []byte("<p>human saved</p>"), designhall.SaveOptions{Base: a.Artifact.HeadVersionID, Kind: "autosave", Author: designhall.UserAuthor("u"), Provenance: json.RawMessage(`{}`), Validate: true, Change: "content"})
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(o.Home, "design-fixture-release"), []byte("release"), 0600); e != nil {
		t.Fatal(e)
	}
	turn = nativeWaitDesign(t, ctx, r, a.Artifact.ID, turn.TurnID)
	if turn.Status != "conflict" || turn.VersionID == nil || turn.Error == nil {
		t.Fatal(turn)
	}
	v, e := o.Design.Store().GetVersion(ctx, *turn.VersionID)
	if e != nil || v == nil || v.Branch != designhall.VariantBranchName(turn.TurnID, 1) {
		t.Fatal(v, e)
	}
	b, e := o.Design.VersionBytes(ctx, *v)
	if e != nil || !strings.Contains(string(b), "native-1") {
		t.Fatal(string(b), e)
	}
	fresh, e := o.Design.Store().RequireArtifact(ctx, a.Artifact.ID)
	if e != nil || fresh.HeadVersionID == nil || *fresh.HeadVersionID != human.Version.ID {
		t.Fatal(fresh, e)
	}
	b, e = os.ReadFile(*o.Design.WorkFile(fresh))
	if e != nil || string(b) != "<p>human saved</p>" {
		t.Fatal(string(b), e)
	}
}
func TestDesignAssistActualManagedCloseJoinsChildAndRestoresHead(t *testing.T) {
	r, o, _ := nativeDesignFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	a := graphArtifact(t, o.Design, "w", "Hero", "<p>base</p>")
	turn, e := r.Start(ctx, identity.User{ID: "u"}, a.Artifact.ID, AssistRequest{Prompt: "DESIGN_FIXTURE_HANG indefinitely", Provider: ptr("fixture")})
	if e != nil || turn.SessionID == nil {
		t.Fatal(turn, e)
	}
	nativeWaitMarker(t, ctx, filepath.Join(o.Home, "design-fixture-started"))
	if e = r.Close(ctx); e != nil {
		t.Fatal(e)
	}
	if o.Manager.IsLive(*turn.SessionID) || o.Manager.LiveCount() != 0 || r.registry.busyOf(a.Artifact.ID) != nil {
		t.Fatal("actual child/claim outlived joined owner")
	}
	b, e := os.ReadFile(*o.Design.WorkFile(a.Artifact))
	if e != nil || string(b) != "<p>base</p>" {
		t.Fatal(string(b), e)
	}
	entries, e := os.ReadDir(o.Temps.Standard)
	if e != nil || len(entries) != 0 {
		t.Fatal("done artifact retained", entries, e)
	}
}
