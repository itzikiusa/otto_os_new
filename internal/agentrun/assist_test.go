package agentrun

import (
	"context"
	"errors"
	"os"
	"otto/internal/core"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type sourceAssistDoc struct {
	key, path               string
	parseFails              bool
	cap                     *time.Duration
	previews                chan string
	loaded, parsed, applied atomic.Int32
	mu                      sync.Mutex
	states                  []AssistState
	liveSeen                []string
	remembered              []bool
}

func (d *sourceAssistDoc) BusyKey() string { return d.key }
func (d *sourceAssistDoc) Load(context.Context) error {
	d.loaded.Add(1)
	return os.WriteFile(d.path, []byte("base"), 0600)
}
func (d *sourceAssistDoc) Prompt() string { return "draw it" }
func (d *sourceAssistDoc) Turn(prompt string) AgentTurn {
	return AgentTurn{Request: TurnRequest{Prompt: prompt}}
}
func (d *sourceAssistDoc) TurnCap() *time.Duration { return d.cap }
func (d *sourceAssistDoc) Live() AssistLive {
	return AssistLive{Path: &d.path, Cap: 1024, Base: []byte("base"), Every: 5 * time.Millisecond}
}
func (d *sourceAssistDoc) OnLive(b []byte) {
	d.mu.Lock()
	d.liveSeen = append(d.liveSeen, string(b))
	d.mu.Unlock()
	d.previews <- string(b)
}
func (d *sourceAssistDoc) live() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string{}, d.liveSeen...)
}
func assertAssistPollStopped(t *testing.T, d *sourceAssistDoc) {
	t.Helper()
	before := d.live()
	if e := os.WriteFile(d.path, []byte("an edit after the job settled"), 0600); e != nil {
		t.Fatal(e)
	}
	time.Sleep(60 * time.Millisecond)
	if !reflect.DeepEqual(d.live(), before) {
		t.Fatal("live poll outlived job", d.live(), before)
	}
}
func (d *sourceAssistDoc) Remember(_ context.Context, _ string, ok bool) {
	d.remembered = append(d.remembered, ok)
}
func (d *sourceAssistDoc) Parse(_ context.Context, reply string) (string, error) {
	d.parsed.Add(1)
	if d.parseFails {
		return "", core.Error{Kind: core.Invalid, Detail: "the agent produced no diagram"}
	}
	return "REPLY", nil
}
func (d *sourceAssistDoc) Apply(_ context.Context, p, sid string) (string, error) {
	d.applied.Add(1)
	return p, nil
}
func (d *sourceAssistDoc) Report(s AssistState) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.states = append(d.states, s)
}

type sourceAssistRunner struct {
	doc        *sourceAssistDoc
	stop       func()
	hang       bool
	calls      atomic.Int32
	killed     []string
	killSignal chan struct{}
	killOnce   sync.Once
	seen       chan string
}

func (r *sourceAssistRunner) RunAgentTurn(ctx context.Context, turn AgentTurn) (TurnResult, error) {
	r.calls.Add(1)
	if turn.Request.OnReady != nil {
		turn.Request.OnReady("sid-1")
	}
	if e := os.WriteFile(r.doc.path, []byte("draft one"), 0600); e != nil {
		return TurnResult{}, e
	}
	select {
	case preview := <-r.doc.previews:
		r.seen <- preview
	case <-ctx.Done():
		return TurnResult{}, ctx.Err()
	}
	if r.stop != nil {
		r.stop()
		if e := os.WriteFile(r.doc.path, []byte("longer draft after stop"), 0600); e != nil {
			return TurnResult{}, e
		}
		if e := waitTurn(ctx, 60*time.Millisecond); e != nil {
			return TurnResult{}, e
		}
	}
	if r.hang {
		<-r.killSignal
		return TurnResult{}, errors.New("owned source hang stopped")
	}
	return TurnResult{Reply: "reply", SessionID: "sid-1"}, nil
}
func (r *sourceAssistRunner) KillSession(_ context.Context, sid string) error {
	r.killed = append(r.killed, sid)
	r.killOnce.Do(func() { close(r.killSignal) })
	return nil
}
func newSourceAssist(t *testing.T) (*sourceAssistDoc, *sourceAssistRunner) {
	t.Helper()
	d := &sourceAssistDoc{key: "doc", path: filepath.Join(t.TempDir(), "doc.txt"), previews: make(chan string, 8)}
	return d, &sourceAssistRunner{doc: d, seen: make(chan string, 8), killSignal: make(chan struct{})}
}
func TestSourceAssistSuccessStopsPollAndAppliesOnce(t *testing.T) {
	d, r := newSourceAssist(t)
	var slots AssistSlots
	claim := slots.Claim("doc")
	defer claim.Close()
	out := RunAssistJob(context.Background(), r, d, claim)
	if out.Kind != AssistApplied || out.Applied == nil || *out.Applied != "REPLY" || out.SessionID == nil || *out.SessionID != "sid-1" || d.applied.Load() != 1 {
		t.Fatal(out, d.applied.Load())
	}
	if !reflect.DeepEqual(d.live(), []string{"draft one"}) {
		t.Fatal(d.live())
	}
	if got := <-r.seen; got != "draft one" {
		t.Fatal(got)
	}
	kinds := []AssistStateKind{}
	for _, s := range d.states {
		kinds = append(kinds, s.Kind)
	}
	if !reflect.DeepEqual(kinds, []AssistStateKind{AssistRunning, AssistApplying, AssistStateApplied}) {
		t.Fatal(kinds)
	}
	if e := os.WriteFile(d.path, []byte("after settled"), 0600); e != nil {
		t.Fatal(e)
	}
	time.Sleep(60 * time.Millisecond)
	if len(d.previews) != 0 {
		t.Fatal("preview outlived job")
	}
	assertAssistPollStopped(t, d)
}
func TestSourceAssistStopNeverParsesOrAppliesAndClaimsAreGenerational(t *testing.T) {
	d, r := newSourceAssist(t)
	var slots AssistSlots
	if slots.Stop("doc") {
		t.Fatal("stopped absent")
	}
	claim := slots.Claim("doc")
	if slots.Claim("doc") != nil {
		t.Fatal("second admitted")
	}
	other := slots.Claim("other")
	if other == nil {
		t.Fatal("independent blocked")
	}
	other.Close()
	r.stop = func() {
		if !slots.Stop("doc") {
			t.Error("missing claim")
		}
	}
	out := RunAssistJob(context.Background(), r, d, claim)
	if out.Kind != AssistStopped || out.SessionID == nil || *out.SessionID != "sid-1" || d.parsed.Load() != 0 || d.applied.Load() != 0 || !claim.Stopped() {
		t.Fatal(out)
	}
	if len(d.previews) != 0 {
		t.Fatal("preview after stop")
	}
	if !reflect.DeepEqual(d.live(), []string{"draft one"}) {
		t.Fatal(d.live())
	}
	if len(d.states) != 2 || d.states[0].Kind != AssistRunning || d.states[1].Kind != AssistStateStopped {
		t.Fatal(d.states)
	}
	assertAssistPollStopped(t, d)
	claim.Close()
	next := slots.Claim("doc")
	defer next.Close()
	if next == nil || next.Stopped() {
		t.Fatal("new generation stopped")
	}
}
func TestSourceAssistParseLoadAndWrongClaimFailures(t *testing.T) {
	for _, kind := range []string{"parse", "load", "claim"} {
		t.Run(kind, func(t *testing.T) {
			d, r := newSourceAssist(t)
			var slots AssistSlots
			key := "doc"
			stage := AssistParse
			if kind == "parse" {
				d.parseFails = true
			}
			if kind == "load" {
				d.path = filepath.Join(d.path, "missing", "doc.txt")
				stage = AssistLoad
			}
			if kind == "claim" {
				key = "another-doc"
				stage = AssistLoad
			}
			claim := slots.Claim(key)
			defer claim.Close()
			out := RunAssistJob(context.Background(), r, d, claim)
			if out.Kind != AssistFailed || out.Stage != stage || out.Err == nil || d.applied.Load() != 0 {
				t.Fatal(out)
			}
			if kind == "parse" {
				var domain core.Error
				if !errors.As(out.Err, &domain) || domain.Kind != core.Invalid || domain.Detail != "the agent produced no diagram" || out.SessionID == nil || *out.SessionID != "sid-1" {
					t.Fatal(out)
				}
				if len(d.states) != 2 || d.states[0].Kind != AssistRunning || d.states[1].Kind != AssistStateFailed || d.states[1].Stage != AssistParse || d.states[1].Err.Error() != "invalid: the agent produced no diagram" {
					t.Fatal(d.states)
				}
			}
			if kind == "load" && out.SessionID != nil {
				t.Fatal("failed load has session", out)
			}
			if kind == "claim" {
				if _, e := os.Stat(d.path); !os.IsNotExist(e) {
					t.Fatal("wrong claim loaded file", e)
				}
			}
			if kind != "parse" && r.calls.Load() != 0 {
				t.Fatal("failed admission ran turn")
			}
			if kind == "claim" && d.loaded.Load() != 0 {
				t.Fatal("wrong claim loaded")
			}
		})
	}
}
func TestSourceAssistDeadlineKillsAndDroppedJobStopsPreview(t *testing.T) {
	for _, drop := range []bool{false, true} {
		t.Run(map[bool]string{false: "deadline", true: "dropped"}[drop], func(t *testing.T) {
			d, r := newSourceAssist(t)
			r.hang = true
			cap := 150 * time.Millisecond
			if !drop {
				d.cap = &cap
			}
			var slots AssistSlots
			claim := slots.Claim("doc")
			defer claim.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan AssistOutcome[string], 1)
			go func() { done <- RunAssistJob(ctx, r, d, claim) }()
			select {
			case <-r.seen:
			case <-time.After(5 * time.Second):
				t.Fatal("preview missing")
			}
			if drop {
				cancel()
			}
			out := <-done
			if !reflect.DeepEqual(d.live(), []string{"draft one"}) {
				t.Fatal(d.live())
			}
			if !drop && (out.Err == nil || out.Err.Error() != "upstream: the agent turn exceeded 0 minutes and was stopped" || out.SessionID == nil || *out.SessionID != "sid-1") {
				t.Fatal(out)
			}
			if d.applied.Load() != 0 {
				t.Fatal(out)
			}
			if !drop && (out.Kind != AssistFailed || out.Stage != AssistDeadline || len(r.killed) != 1 || r.killed[0] != "sid-1") {
				t.Fatal(out, r.killed)
			}
			if e := os.WriteFile(d.path, []byte("edit after job"), 0600); e != nil {
				t.Fatal(e)
			}
			time.Sleep(60 * time.Millisecond)
			if len(d.previews) != 0 {
				t.Fatal("preview after job")
			}
			assertAssistPollStopped(t, d)
		})
	}
}
