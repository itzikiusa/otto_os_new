//go:build (darwin || linux) && cgo

package sessionmanager

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"otto/internal/core"
	"otto/internal/sessionmodel"
	"otto/internal/transcript"
)

// Narrow typed operations, never a generic externally callable JSON-RPC proxy.
type nativeTurnController interface {
	HumanStartNativeTurnChecked(context.Context, string, string, bool, uint64, string, func(context.Context) error) (string, error)
	HumanInterruptNativeTurnChecked(context.Context, string, string, bool, uint64, string, func(context.Context) error) error
	NativeTranscript(context.Context, string) (transcript.Transcript, error)
}

const nativeTurnFixtureID = "019a2a0a-0000-7000-8000-000000000001"

func nativeTurnFixture(status string) map[string]any {
	return map[string]any{"id": nativeTurnFixtureID, "items": []any{}, "status": status}
}
func requireNativeTurnController(t *testing.T, m *Manager) nativeTurnController {
	t.Helper()
	api, ok := any(m).(nativeTurnController)
	if !ok {
		t.Fatal("actual Manager has no typed native turn/interrupt/transcript boundary")
	}
	return api
}

// Exact required notification/item fields follow the generated installed
// 0.165.0 schemas. Duplicate completion exercises ID-based projection upserts.
func sendNativeTurnCompletion(send func(any) error, text string) error {
	user := map[string]any{"id": "native-user-1", "type": "userMessage", "content": []any{map[string]any{"type": "text", "text": text, "text_elements": []any{}}}}
	assistant := map[string]any{"id": "native-assistant-1", "type": "agentMessage", "text": "Hello world"}
	for _, msg := range []any{
		map[string]any{"method": "item/completed", "params": map[string]any{"threadId": nativeThreadFixtureID, "turnId": nativeTurnFixtureID, "completedAtMs": int64(1793188800000), "item": user}},
		map[string]any{"method": "item/started", "params": map[string]any{"threadId": nativeThreadFixtureID, "turnId": nativeTurnFixtureID, "startedAtMs": int64(1793188800000), "item": map[string]any{"id": "native-assistant-1", "type": "agentMessage", "text": ""}}},
		map[string]any{"method": "item/agentMessage/delta", "params": map[string]any{"threadId": nativeThreadFixtureID, "turnId": nativeTurnFixtureID, "itemId": "native-assistant-1", "delta": "Hello"}},
		map[string]any{"method": "item/agentMessage/delta", "params": map[string]any{"threadId": nativeThreadFixtureID, "turnId": nativeTurnFixtureID, "itemId": "native-assistant-1", "delta": " world"}},
		map[string]any{"method": "item/completed", "params": map[string]any{"threadId": nativeThreadFixtureID, "turnId": nativeTurnFixtureID, "completedAtMs": int64(1793188800001), "item": assistant}},
		map[string]any{"method": "item/completed", "params": map[string]any{"threadId": nativeThreadFixtureID, "turnId": nativeTurnFixtureID, "completedAtMs": int64(1793188800001), "item": assistant}},
		map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": nativeThreadFixtureID, "turn": nativeTurnFixture("completed")}},
	} {
		if e := send(msg); e != nil {
			return e
		}
	}
	return nil
}

func TestManagerNativeTurnRequiresAcknowledgedThreadAndCurrentAuthority(t *testing.T) {
	m, _, _, ws := fixture(t)
	m.options.Isolated = true
	spec, path := nativeThreadCommand(t, ws, "")
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
	api := requireNativeTurnController(t, m)
	epoch := nativeThreadEpoch(t, m, row.ID)
	_, e := api.HumanStartNativeTurnChecked(context.Background(), row.ID, "owner", false, epoch, "before real thread", func(context.Context) error { return nil })
	nativeThreadErrorKind(t, e, core.Conflict)
	if len(nativeThreadLog(t, path).Requests) != 0 {
		t.Fatal("turn started before actual thread identity was acknowledged/persisted")
	}
	_ = attachNativeThread(t, m, row.ID)
	_, e = api.HumanStartNativeTurnChecked(context.Background(), row.ID, "owner", false, epoch+1, "stale", func(context.Context) error { return nil })
	nativeThreadErrorKind(t, e, core.Conflict)
	_, e = api.HumanStartNativeTurnChecked(context.Background(), row.ID, "owner", false, epoch, "revoked", func(context.Context) error { return failure(core.Forbidden, "role revoked") })
	nativeThreadErrorKind(t, e, core.Forbidden)
	if len(nativeThreadLog(t, path).Requests) != 1 {
		t.Fatal("stale/revoked typed turn reached native writer")
	}
}

func TestManagerNativeTurnStartOwnsActiveTurnAndRejectsImplicitSteering(t *testing.T) {
	m, repo, _, ws := fixture(t)
	m.options.Isolated = true
	spec, path := nativeThreadCommand(t, ws, "")
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
	_ = attachNativeThread(t, m, row.ID)
	api := requireNativeTurnController(t, m)
	epoch := nativeThreadEpoch(t, m, row.ID)
	id, e := api.HumanStartNativeTurnChecked(context.Background(), row.ID, "owner", false, epoch, "typed native input", func(context.Context) error { return nil })
	if e != nil || id != nativeTurnFixtureID {
		t.Fatalf("real turn acknowledgement missing: id=%q err=%v", id, e)
	}
	fresh, e := repo.Get(context.Background(), row.ID)
	if e != nil || fresh.Status != sessionmodel.Working {
		t.Fatalf("acknowledged native turn absent from existing status: %+v %v", fresh, e)
	}
	_, e = api.HumanStartNativeTurnChecked(context.Background(), row.ID, "owner", false, epoch, "must remain a draft", func(context.Context) error { return nil })
	nativeThreadErrorKind(t, e, core.Conflict)
	log := nativeThreadLog(t, path)
	if len(log.Requests) != 2 || log.Requests[1].Method != "turn/start" {
		t.Fatalf("busy send silently became native steering or duplicate work: %+v", log.Requests)
	}
	if m.LiveHandle(row.ID) != nil || m.LiveCount() != 1 {
		t.Fatal("typed native input created another PTY/session")
	}
}

func TestManagerNativeTurnCompletionBeforeReplyProjectsNormalizedTranscriptExactlyOnce(t *testing.T) {
	m, repo, _, ws := fixture(t)
	m.options.Isolated = true
	spec, _ := nativeThreadCommand(t, ws, "complete-before-ack")
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
	_ = attachNativeThread(t, m, row.ID)
	api := requireNativeTurnController(t, m)
	if id, e := api.HumanStartNativeTurnChecked(context.Background(), row.ID, "owner", false, nativeThreadEpoch(t, m, row.ID), "question from native wire", func(context.Context) error { return nil }); e != nil || id != nativeTurnFixtureID {
		t.Fatalf("turn result: %q %v", id, e)
	}
	eventually(t, "completion-before-reply left session working", func() bool {
		fresh, e := repo.Get(context.Background(), row.ID)
		return e == nil && fresh.Status == sessionmodel.Idle
	})
	view, e := api.NativeTranscript(context.Background(), row.ID)
	if e != nil {
		t.Fatal(e)
	}
	if view.Provider != transcript.ProviderCodex || view.SessionID == nil || *view.SessionID != nativeThreadFixtureID || view.UnavailableReason != nil {
		t.Fatalf("native projection invented a separate transcript domain: %+v", view)
	}
	user, answer := 0, 0
	for _, turn := range view.Turns {
		for _, block := range turn.Blocks {
			if block.Kind == "text" {
				if turn.Role == transcript.RoleUser && block.MD == "question from native wire" {
					user++
				}
				if turn.Role == transcript.RoleAssistant && block.MD == "Hello world" {
					answer++
				}
				if strings.Contains(block.MD, "HelloHello") {
					t.Fatal("final native item text was appended to already projected deltas")
				}
			}
		}
	}
	if user != 1 || answer != 1 {
		t.Fatalf("native wire items were duplicated/lost: user=%d assistant=%d view=%+v", user, answer, view)
	}
	if _, _, e = m.ShutdownForRestart(context.Background()); e != nil {
		t.Fatal(e)
	}
	next := New(repo, m.events, m.providers, m.options)
	t.Cleanup(func() { _, _ = next.ShutdownAndRetire(context.Background()) })
	nextAPI := requireNativeTurnController(t, next)
	stored, e := nextAPI.NativeTranscript(context.Background(), row.ID)
	if e != nil || len(stored.Turns) != len(view.Turns) || stored.Cursor != view.Cursor {
		t.Fatalf("native transcript was only transient memory: %+v %v", stored, e)
	}
}

func TestManagerNativeInterruptAcknowledgementWaitsForAuthoritativeCompletion(t *testing.T) {
	m, repo, _, ws := fixture(t)
	m.options.Isolated = true
	spec, path := nativeThreadCommand(t, ws, "")
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
	_ = attachNativeThread(t, m, row.ID)
	api := requireNativeTurnController(t, m)
	epoch := nativeThreadEpoch(t, m, row.ID)
	id, e := api.HumanStartNativeTurnChecked(context.Background(), row.ID, "owner", false, epoch, "interrupt me", func(context.Context) error { return nil })
	if e != nil {
		t.Fatal(e)
	}
	e = api.HumanInterruptNativeTurnChecked(context.Background(), row.ID, "owner", false, epoch, "wrong-turn", func(context.Context) error { return nil })
	nativeThreadErrorKind(t, e, core.Conflict)
	if e = api.HumanInterruptNativeTurnChecked(context.Background(), row.ID, "owner", false, epoch, id, func(context.Context) error { return nil }); e != nil {
		t.Fatal(e)
	}
	fresh, e := repo.Get(context.Background(), row.ID)
	if e != nil || fresh.Status != sessionmodel.Working {
		t.Fatal("interrupt RPC acknowledgement fabricated turn completion")
	}
	if e = os.WriteFile(path+".release", []byte("complete actual interrupt"), 0600); e != nil {
		t.Fatal(e)
	}
	eventually(t, "actual interrupted notification did not settle existing status", func() bool {
		fresh, e := repo.Get(context.Background(), row.ID)
		return e == nil && fresh.Status == sessionmodel.Idle
	})
	if !m.IsLive(row.ID) || m.LiveHandle(row.ID) != nil {
		t.Fatal("native interrupt killed process or launched a PTY")
	}
	if len(nativeThreadLog(t, path).Requests) != 3 {
		t.Fatal("wrong-turn interrupt reached native peer")
	}
}

func TestManagerNativeTurnRPCRejectionKeepsThreadLiveWithoutAcceptedPrompt(t *testing.T) {
	m, repo, _, ws := fixture(t)
	m.options.Isolated = true
	spec, _ := nativeThreadCommand(t, ws, "reject-turn")
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
	_ = attachNativeThread(t, m, row.ID)
	api := requireNativeTurnController(t, m)
	if _, e := api.HumanStartNativeTurnChecked(context.Background(), row.ID, "owner", false, nativeThreadEpoch(t, m, row.ID), "rejected prompt", func(context.Context) error { return nil }); e == nil {
		t.Fatal("native RPC rejection was reported as success")
	}
	fresh, e := repo.Get(context.Background(), row.ID)
	if e != nil || fresh.Status != sessionmodel.Idle || !m.IsLive(row.ID) {
		t.Fatalf("request-level rejection killed or marked thread working: %+v %v", fresh, e)
	}
	view, e := api.NativeTranscript(context.Background(), row.ID)
	if e != nil {
		t.Fatal(e)
	}
	for _, turn := range view.Turns {
		for _, block := range turn.Blocks {
			if strings.Contains(block.MD, "rejected prompt") {
				t.Fatal("rejected draft was fabricated as accepted transcript input")
			}
		}
	}
}

func TestManagerNativeTurnCancellationAfterWriteRetiresWithoutReplay(t *testing.T) {
	m, repo, _, ws := fixture(t)
	m.options.Isolated = true
	spec, path := nativeThreadCommand(t, ws, "hold-turn-ack")
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
	_ = attachNativeThread(t, m, row.ID)
	api := requireNativeTurnController(t, m)
	epoch := nativeThreadEpoch(t, m, row.ID)
	a := nativeThreadLog(t, path)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, e := api.HumanStartNativeTurnChecked(ctx, row.ID, "owner", false, epoch, "possibly delivered", func(context.Context) error { return nil })
		done <- e
	}()
	eventually(t, "real peer did not observe typed turn", func() bool { return len(nativeThreadLog(t, path).Requests) == 2 })
	cancel()
	select {
	case e := <-done:
		if !errors.Is(e, context.Canceled) {
			t.Fatalf("turn cancellation lost cause: %v", e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ambiguous native turn failed to retire/join")
	}
	assertNativeManagerChildReaped(t, a.PID)
	fresh, e := repo.Get(context.Background(), row.ID)
	if e != nil || fresh.ProviderSessionID == nil || *fresh.ProviderSessionID != nativeThreadFixtureID || m.IsLive(row.ID) {
		t.Fatal("ambiguous turn lost durable thread or kept writer enabled")
	}
	if len(nativeThreadLog(t, path).Requests) != 2 {
		t.Fatal("ambiguous native input was automatically replayed")
	}
}
