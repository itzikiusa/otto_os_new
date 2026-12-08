package browserlive

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

type sessionCaptureHooks struct {
	mu         sync.Mutex
	actions    []OutwardAction
	audits     []LiveAudit
	requestErr error
	decision   *bool
	wait       bool
	entered    chan struct{}
}

func (h *sessionCaptureHooks) Audit(_ context.Context, a LiveAudit) {
	h.mu.Lock()
	h.audits = append(h.audits, a)
	h.mu.Unlock()
}
func (*sessionCaptureHooks) SessionChanged(LiveSessionInfo) {}
func (*sessionCaptureHooks) InstallProgress(InstallJob)     {}
func (h *sessionCaptureHooks) RequestApproval(_ context.Context, a OutwardAction) (string, error) {
	h.mu.Lock()
	h.actions = append(h.actions, a)
	h.mu.Unlock()
	return "approval-fixture", h.requestErr
}
func (h *sessionCaptureHooks) AwaitApproval(ctx context.Context, _ string, budget time.Duration) *bool {
	if budget != 600*time.Second {
		panic("wrong source approval budget")
	}
	if h.entered != nil {
		close(h.entered)
	}
	if h.wait {
		<-ctx.Done()
		return nil
	}
	return h.decision
}
func sessionWithHooks(t *testing.T, f *sessionFixture, h LiveHooks, options SessionOptions) *LiveSession {
	t.Helper()
	s, e := CreateLiveSession(context.Background(), f.process, OpenParams{TabID: "tab", WorkspaceID: "workspace", OwnerID: "owner", Profile: EphemeralProfile, Viewport: DefaultViewport()}, t.TempDir(), h, options)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		s.Close(ctx, "closed")
	})
	return s
}
func TestLiveSessionOutwardApprovalOneRequestAndNoURLSecrets(t *testing.T) {
	for _, approved := range []bool{true, false} {
		t.Run(map[bool]string{true: "approved", false: "denied"}[approved], func(t *testing.T) {
			f := newSessionFixture(t)
			h := &sessionCaptureHooks{decision: &approved}
			s := sessionWithHooks(t, f, h, SessionOptions{})
			s.OnTargetInfo("Example", "https://8.8.8.8/private?secret=token")
			if e := s.AgentAcquire(); e != nil {
				t.Fatal(e)
			}
			empty := ""
			s.HoldOutward(context.Background(), Paused{RequestID: "paused-request", Method: "POST", URL: "https://1.1.1.1/post?password=secret"}, &empty)
			method := "Fetch.failRequest"
			if approved {
				method = "Fetch.continueRequest"
			}
			waitSessionCommand(t, f, method, 1)
			cmd := f.last(method)
			if sid, exists := cmd["sessionId"]; !exists || sid != "" {
				t.Fatal(cmd)
			}
			if cmd["params"].(map[string]any)["requestId"] != "paused-request" {
				t.Fatal(cmd)
			}
			h.mu.Lock()
			actions := append([]OutwardAction(nil), h.actions...)
			h.mu.Unlock()
			if len(actions) != 1 || actions[0].TargetHost != "1.1.1.1" || actions[0].PageOrigin != "https://8.8.8.8" || actions[0].ScreenshotPath == nil {
				t.Fatal(actions)
			}
			if bytes, e := os.ReadFile(*actions[0].ScreenshotPath); e != nil || string(bytes) != "image fixture" {
				t.Fatal(string(bytes), e)
			}
			encoded, _ := json.Marshal(actions[0])
			if strings.Contains(string(encoded), "password") || strings.Contains(string(encoded), "secret=token") {
				t.Fatal("approval leaked URL", string(encoded))
			}
			deadline := time.Now().Add(time.Second)
			for {
				h.mu.Lock()
				n := len(h.audits)
				h.mu.Unlock()
				if n > 0 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("outward audit missing")
				}
				time.Sleep(time.Millisecond)
			}
		})
	}
}
func TestLiveSessionOutwardUnavailableAndCanceledStayDenied(t *testing.T) {
	t.Run("unavailable", func(t *testing.T) {
		f := newSessionFixture(t)
		h := &sessionCaptureHooks{requestErr: errors.New("queue unavailable")}
		s := sessionWithHooks(t, f, h, SessionOptions{})
		s.HoldOutward(context.Background(), Paused{RequestID: "R", Method: "POST", URL: "https://1.1.1.1/"}, nil)
		waitSessionCommand(t, f, "Fetch.failRequest", 1)
		if f.count("Fetch.continueRequest") != 0 {
			t.Fatal("queue failure approved request")
		}
	})
	t.Run("close cancels pending", func(t *testing.T) {
		f := newSessionFixture(t)
		h := &sessionCaptureHooks{wait: true, entered: make(chan struct{})}
		s := sessionWithHooks(t, f, h, SessionOptions{})
		finished := make(chan struct{})
		go func() {
			s.HoldOutward(context.Background(), Paused{RequestID: "R", Method: "POST", URL: "https://1.1.1.1/"}, nil)
			close(finished)
		}()
		select {
		case <-h.entered:
		case <-time.After(time.Second):
			t.Fatal("approval not waiting")
		}
		s.Close(context.Background(), "closed")
		select {
		case <-finished:
		case <-time.After(time.Second):
			t.Fatal("approval task outlived close")
		}
		waitSessionCommand(t, f, "Fetch.failRequest", 1)
		if f.count("Fetch.continueRequest") != 0 {
			t.Fatal("closed session approved request")
		}
	})
}
func TestLiveSessionDialogTimerSupersessionAndJoinedClose(t *testing.T) {
	f := newSessionFixture(t)
	timers := make(chan chan time.Time, 2)
	s := sessionWithHooks(t, f, NoopHooks{}, SessionOptions{After: func(d time.Duration) <-chan time.Time {
		if d != 60*time.Second {
			panic("wrong source dialog budget")
		}
		timer := make(chan time.Time, 1)
		timers <- timer
		return timer
	}})
	raw := json.RawMessage(`{"type":"prompt","message":"message","defaultPrompt":"default","url":"https://8.8.8.8/"}`)
	s.onEvent(&CDPEvent{Method: "Page.javascriptDialogOpening", Params: raw})
	timer := <-timers
	s.onEvent(&CDPEvent{Method: "Page.javascriptDialogClosed", Params: json.RawMessage(`{}`)})
	timer <- time.Now()
	s.onEvent(&CDPEvent{Method: "Page.javascriptDialogOpening", Params: raw})
	timer = <-timers
	timer <- time.Now()
	waitSessionCommand(t, f, "Page.handleJavaScriptDialog", 1)
	s.Close(context.Background(), "closed")
	select {
	case <-s.CloseDone():
	default:
		t.Fatal("close returned before own tasks joined")
	}
	if f.count("Page.handleJavaScriptDialog") != 1 {
		t.Fatal("superseded timer dismissed a later dialog")
	}
}
