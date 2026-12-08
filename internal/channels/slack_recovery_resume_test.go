package channels

import (
	"context"
	"strings"
	"testing"

	"otto/internal/channelmodel"
	"otto/internal/core"
	"otto/internal/sessionmodel"
)

func TestSlackRecoveryCaptureProvidersKeepNilIDLateCaptureChance(t *testing.T) {
	for _, provider := range []string{"codex", "agy"} {
		t.Run(provider, func(t *testing.T) {
			b, r, s := bridgeFixture(t)
			row := bridgeRow(t, r, "late-capture", `{"source":"channel","channel":"slack","chat":"C","thread":"10.000001"}`)
			if _, e := s.Writer.Exec("UPDATE sessions SET provider=?,provider_session_id=NULL,status='reconnectable' WHERE id=?", provider, row.ID); e != nil {
				t.Fatal(e)
			}
			if !b.manager.ProviderSupportsResume(provider) {
				t.Fatal("fixture does not support source resume")
			}
			thread := "10.000001"
			key := bridgeConversation(channelmodel.Slack, Inbound{WorkspaceID: "w", Chat: "C", Thread: &thread})
			b.mapSession(key, row.ID)
			got, e := b.lookupSessionChecked(context.Background(), key)
			if e != nil || got != row.ID {
				t.Fatal("bridge discarded provider before EnsureLive could late-capture its conversation ID", provider, got, e)
			}
			saved, e := r.Get(context.Background(), row.ID)
			if e != nil || strings.Contains(string(saved.Meta), `"channel_detached":true`) {
				t.Fatal("late-capture candidate was durably detached", saved, e)
			}
		})
	}
}
func TestSlackRecoveryResumeErrorsRequireFreshUnusableNonliveEvidence(t *testing.T) {
	type policy interface {
		canRecoverAfterResumeError(context.Context, string) bool
	}
	// Read a real selected row after a hypothetical EnsureLive error. Policy must
	// inspect state/capabilities, never classify error wording or launch anything.
	for _, c := range []struct {
		name, provider, id       string
		status                   sessionmodel.Status
		remove, closeStore, want bool
	}{
		{name: "valid-claude-transient-error", provider: "claude", id: "same-thread", status: sessionmodel.Reconnectable},
		{name: "codex-forkguard-retains-captured-id", provider: "codex", id: "captured-thread", status: sessionmodel.Reconnectable},
		{name: "codex-latecapture-remains-pending", provider: "codex", status: sessionmodel.Reconnectable},
		{name: "agy-latecapture-remains-pending", provider: "agy", status: sessionmodel.Reconnectable},
		{name: "holder-or-database-read-failure", provider: "claude", id: "same-thread", status: sessionmodel.Reconnectable, closeStore: true},
		{name: "deleted-nonlive-row", provider: "claude", status: sessionmodel.Reconnectable, remove: true, want: true},
		{name: "explicit-terminal-nonlive-row", provider: "codex", status: sessionmodel.Exited, want: true},
		{name: "nonresumable-claude-nil-id", provider: "claude", status: sessionmodel.Reconnectable, want: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			b, r, s := bridgeFixture(t)
			decision, ok := any(b).(policy)
			if !ok {
				t.Fatal("EnsureLive failures have no checked fresh-row replacement policy")
			}
			row := bridgeRow(t, r, c.name, `{"source":"channel","channel":"slack","chat":"C","thread":"10.000001"}`)
			var id any
			if c.id != "" {
				id = c.id
			}
			if _, e := s.Writer.Exec("UPDATE sessions SET provider=?,provider_session_id=?,status=? WHERE id=?", c.provider, id, c.status, row.ID); e != nil {
				t.Fatal(e)
			}
			thread := "10.000001"
			key := bridgeConversation(channelmodel.Slack, Inbound{WorkspaceID: "w", Chat: "C", Thread: &thread})
			b.mapSession(key, row.ID)
			if c.remove {
				if e := r.Delete(context.Background(), row.ID); e != nil {
					t.Fatal(e)
				}
			}
			if c.closeStore {
				if e := s.Close(); e != nil {
					t.Fatal(e)
				}
			}
			if got := decision.canRecoverAfterResumeError(context.Background(), row.ID); got != c.want {
				t.Fatal("resume error replaced valid/unknown binding or blocked proven stale row", got, c.want)
			}
			b.mu.Lock()
			bound := b.sessions[key]
			b.mu.Unlock()
			if bound != row.ID {
				t.Fatal("classification itself discarded binding")
			}
			if !c.remove && !c.closeStore {
				saved, e := r.Get(context.Background(), row.ID)
				if e != nil || strings.Contains(string(saved.Meta), `"channel_detached":true`) {
					t.Fatal("classification durably detached row", saved, e)
				}
			}
		})
	}
}

func TestSlackRecoveryMissingRowsRespectOriginalProcessEvidence(t *testing.T) {
	for _, c := range []struct {
		name                           string
		handle, exited, deferred, want bool
	}{
		{"no-original-owner", false, false, false, true}, {"live-or-unknown-original-handle", true, false, false, false}, {"positively-exited-original-handle", true, true, false, true}, {"deferred-holder-unknown", false, false, true, false}, {"deferred-authority-still-unknown-despite-old-exit", true, true, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			safe := channelProcessAllowsReplacement(c.handle, c.exited, c.deferred)
			if safe != c.want {
				t.Fatal("original process evidence misclassified", safe, c.want)
			}
			missing := core.Error{Kind: core.NotFound, Detail: "removed"}
			if got := resumeErrorCanRecover(sessionmodel.Session{}, missing, safe, false, false); got != c.want {
				t.Fatal("missing row overrode live/unknown original process", got, c.want)
			}
		})
	}
	if resumeErrorCanRecover(sessionmodel.Session{}, core.Error{Kind: core.Internal, Detail: "database unavailable"}, true, false, false) {
		t.Fatal("database uncertainty authorized replacement")
	}
}
