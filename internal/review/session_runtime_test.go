//go:build otto_review_runtime && !otto_git_plugin_only

package review

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"otto/internal/meta"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestSourceRuntimeReviewerUsesActualManagedPTYAndReleasesIt(t *testing.T) {
	for _, resumable := range []bool{false, true} {
		t.Run(map[bool]string{false: "kill", true: "suspend"}[resumable], func(t *testing.T) {
			script := filepath.Join(t.TempDir(), "private-review-agent")
			body := `#!/bin/sh
printf 'private review ready\n'
while IFS= read -r line; do
 printf 'private review read\n'
 printf '%s\n' "$line" >> "./private-review-agent.received"
 case "$line" in
 /*otto-review-*.json)
  printf 'target=%s\n' "$line" >> "./private-review-agent.writes"
  printf '[{"body":"partial"}' > "$line"
  sleep 0.05
  printf '[{"path":"a.rs","line":"42-45","severity":"major","summary":"private verified finding"}]' > "$line.tmp"
  mv "$line.tmp" "$line"
  printf 'published=%s\n' "$line" >> "./private-review-agent.writes"
  printf 'private review published\n'
 ;;
 esac
done
`
			must(t, os.WriteFile(script, []byte(body), 0700))
			override := meta.ProviderOverride{Cmd: script, Args: []string{}}
			if resumable {
				override.ResumeArgs = []string{"--resume", "{sid}"}
			}
			f := newSessionRunnerFixture(t, nil, map[string]meta.ProviderOverride{"fixture": override})
			// Source ForAgent removes a temp grant that covers HOME. This fixture's
			// fake HOME is below the wrapper TMPDIR, so sibling test directories
			// deliberately receive no write grant. Keep agent artifacts in its
			// explicitly permitted workspace instead of broadening confinement.
			resultDir, e := os.MkdirTemp(f.ws.RootPath, "review-results-")
			must(t, e)
			f.runner.o.TempDir = resultDir
			v := newReview(t, f.reviews)
			states := NewSharedStates([]AgentState{stateAgent("Private reviewer", "pending")})
			must(t, f.reviews.SetAgents(context.Background(), v.ID, states.Snapshot()))
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			var captured atomic.Pointer[pty.Handle]
			observeDone := make(chan struct{})
			observeCtx, observeCancel := context.WithCancel(ctx)
			go func() {
				defer close(observeDone)
				tick := time.NewTicker(10 * time.Millisecond)
				defer tick.Stop()
				for {
					for _, a := range states.Snapshot() {
						if a.SessionID != nil {
							if h := f.manager.LiveHandle(*a.SessionID); h != nil {
								captured.Store(h)
								return
							}
						}
					}
					select {
					case <-observeCtx.Done():
						return
					case <-tick.C:
					}
				}
			}()
			result := f.runner.Run(ctx, SessionRunRequest{Workspace: f.ws, User: f.user, Provider: "fixture", CWD: f.ws.RootPath, ReviewID: v.ID, AgentIndex: 0, States: states, Prompt: "Review the owned fixture only.", TimeoutSeconds: 10, MaxAttempts: ptr(uint32(1))})
			observeCancel()
			<-observeDone
			if result.Errored || len(result.Findings) != 1 || result.Findings[0].Body != "private verified finding" || result.Findings[0].Line == nil || *result.Findings[0].Line != 42 || result.Findings[0].LineEnd == nil || *result.Findings[0].LineEnd != 45 {
				trace := func(p string) string {
					b, e := os.ReadFile(p)
					if e != nil {
						return e.Error()
					}
					if len(b) > 4096 {
						b = b[len(b)-4096:]
					}
					return fmt.Sprintf("%q", b)
				}
				if h := captured.Load(); h != nil {
					b := h.Scrollback(200)
					if len(b) > 4096 {
						b = b[len(b)-4096:]
					}
					t.Logf("private bounded PTY tail: %q", b)
				} else {
					t.Log("no live private handle observed")
				}
				t.Log("private received tail:", trace(filepath.Join(f.ws.RootPath, "private-review-agent.received")), "private write markers:", trace(filepath.Join(f.ws.RootPath, "private-review-agent.writes")))
				files, e := os.ReadDir(f.runner.o.TempDir)
				t.Log("private artifact listing:", files, e)
				t.Log("private result:", trace(FindingsPathIn(f.runner.o.TempDir, v.ID, 0)))
				if stored, e := f.reviews.GetReview(context.Background(), v.ID); e == nil {
					t.Logf("private terminal agent state: %+v", stored.Agents)
				} else {
					t.Log("private state error", e)
				}
				t.Fatal(result)
			}
			row, e := f.reviews.GetReview(ctx, v.ID)
			must(t, e)
			if row.Agents[0].Status != "done" || row.Agents[0].SessionID == nil || row.Agents[0].CommentCount != 1 {
				t.Fatal(row)
			}
			sid := *row.Agents[0].SessionID
			session, e := f.manager.Get(ctx, sid)
			must(t, e)
			var metadata map[string]any
			must(t, json.Unmarshal(session.Meta, &metadata))
			if metadata["read_only"] != true || metadata["project_settings"] != false {
				t.Fatal("source security metadata missing", string(session.Meta))
			}
			f.runner.StopSessions(ctx, []string{sid})
			after, e := f.manager.Get(ctx, sid)
			must(t, e)
			want := sessionmodel.Exited
			if resumable {
				want = sessionmodel.Reconnectable
			}
			if after.Status != want || f.manager.IsLive(sid) {
				t.Fatal("actual reviewer PTY retained", after.Status, want)
			}
			f.runner.StopSessions(ctx, []string{sid})
		})
	}
}
