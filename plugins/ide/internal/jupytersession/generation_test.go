package jupyter

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

var origin = time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)

func fixtureKey() string { return strings.Repeat("ab", 32) }

func TestExactSignedFrames(t *testing.T) {
	const signed = "3def6014e7acfc10a92917d32ac260bd24cec11dcafcf6fe6041907ea08aaac5"
	parts := [4][]byte{
		[]byte(`{"msg_id":"kernel-1","username":"kernel","session":"peer-session","msg_type":"status","version":"5.3"}`),
		[]byte(`{"msg_id":"exec-1","username":"runtimelib","session":"host-session","msg_type":"execute_request","version":"5.3"}`),
		[]byte(`{}`),
		[]byte(`{"execution_state":"idle"}`),
	}
	frames := signedFrame(fixtureKey(), [][]byte{[]byte("status.topic")}, parts, [][]byte{{0, 255}})
	if string(frames[2]) != signed {
		t.Fatalf("signature = %s", frames[2])
	}
	got, ok := authenticate(fixtureKey(), frames)
	if !ok || got.parent == nil || got.parent.MessageID != "exec-1" || got.header.Session != "peer-session" || got.header.Date == nil || !got.header.Date.Equal(time.Unix(0, 0)) {
		t.Fatalf("authenticated frame = %#v, %v", got, ok)
	}
	frames[7] = []byte{99}
	if _, ok := authenticate(fixtureKey(), frames); !ok {
		t.Fatal("opaque buffer unexpectedly changes the signature")
	}
	cases := map[string]func([][]byte){
		"content-whitespace": func(f [][]byte) { f[6] = []byte(`{"execution_state": "idle"}`) },
		"metadata":           func(f [][]byte) { f[5] = []byte(`{"a":1}`) },
		"routing-delimiter":  func(f [][]byte) { f[1] = []byte("invalid") },
		"uppercase-hex":      func(f [][]byte) { f[2] = []byte(strings.ToUpper(string(f[2]))) },
		"parent-modified":    func(f [][]byte) { f[4] = []byte("{}") },
	}
	for name, alter := range cases {
		t.Run(name, func(t *testing.T) {
			copy := append([][]byte(nil), frames...)
			alter(copy)
			if _, ok := authenticate(fixtureKey(), copy); ok {
				t.Fatal("invalid authenticated frame admitted")
			}
		})
	}
	if _, ok := authenticate(fixtureKey(), frames[:6]); ok {
		t.Fatal("incomplete multipart admitted")
	}
	if _, ok := authenticate(strings.Repeat("\xab", 32), frames); ok {
		t.Fatal("used binary hex instead of ASCII connection key")
	}
}

type fixture struct {
	t          *testing.T
	g          *Generation
	generation string
	lease      string
}

func newFixture(t *testing.T, mode InterruptMode, generation string) *fixture {
	t.Helper()
	serial := 0
	g, err := NewGeneration(Config{
		GenerationID: generation, InterruptMode: mode,
		NewMessageID: func() string {
			serial++
			return fmt.Sprintf("%s-wire-%d", generation, serial)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{t, g, generation, generation + "-lease"}
}

func noError(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func onlyWrite(t *testing.T, effects []Effect) Write {
	t.Helper()
	var writes []Write
	for _, effect := range effects {
		if write, ok := effect.(Write); ok {
			writes = append(writes, write)
		}
	}
	if len(writes) != 1 {
		t.Fatalf("want one write, got %#v", effects)
	}
	return writes[0]
}

func findNotice(t *testing.T, effects []Effect, kind string, id uint64) Notice {
	t.Helper()
	for _, effect := range effects {
		if value, ok := effect.(Notice); ok && value.Kind == kind && value.Request == id {
			return value
		}
	}
	t.Fatalf("missing %s/%d in %#v", kind, id, effects)
	return Notice{}
}

func assertNoNotice(t *testing.T, effects []Effect, kind string) {
	t.Helper()
	for _, effect := range effects {
		if got, ok := effect.(Notice); ok && got.Kind == kind {
			t.Fatalf("unexpected %s notice", kind)
		}
	}
}

func noActions(t *testing.T, effects []Effect) {
	t.Helper()
	for _, effect := range effects {
		switch effect.(type) {
		case Write, Action:
			t.Fatalf("unexpected outbound action %#v", effect)
		}
	}
}

func hasAction(t *testing.T, effects []Effect, want Action) {
	t.Helper()
	for _, effect := range effects {
		if act, ok := effect.(Action); ok && act == want {
			return
		}
	}
	t.Fatalf("missing action %#v in %#v", want, effects)
}

func inbound(t *testing.T, parentID, typ, raw string) [][]byte {
	t.Helper()
	peer, err := json.Marshal(header{MessageID: "kernel-message", Session: "kernel-session", Username: "kernel", Version: "5.3", Type: typ})
	noError(t, err)
	parent := []byte("{}")
	if parentID != "" {
		parent, err = json.Marshal(header{MessageID: parentID, Session: "client-session", Username: "runtimelib", Version: "5.3", Type: "request"})
		noError(t, err)
	}
	return signedFrame(fixtureKey(), nil, [4][]byte{peer, parent, []byte("{}"), []byte(raw)}, nil)
}

func (f *fixture) receive(channel Channel, parentID, typ, raw string, now time.Time) []Effect {
	f.t.Helper()
	return f.g.Receive(f.generation, f.lease, channel, inbound(f.t, parentID, typ, raw), now)
}

func (f *fixture) starting() Write {
	f.t.Helper()
	_, err := f.g.Prepare(1, "27.3.0")
	noError(f.t, err)
	noError(f.t, f.g.Start(2, 1))
	_, err = f.g.KernelSpawned(LaunchLease{f.lease, 33001, 33001}, f.generation+"-client", fixtureKey(), origin)
	noError(f.t, err)
	if _, err = f.g.Connected(f.lease, origin); err == nil {
		f.t.Fatal("transport connected without group registration")
	}
	out, err := f.g.RegisterGroup(3, 2, f.lease)
	noError(f.t, err)
	hasAction(f.t, out, Action{Kind: AllowKernelExec, Lease: f.lease})
	out, err = f.g.Connected(f.lease, origin)
	noError(f.t, err)
	probe := onlyWrite(f.t, out)
	f.g.CompleteSend(f.lease, probe.MessageID, nil, origin)
	return probe
}

func (f *fixture) ready() {
	f.t.Helper()
	probe := f.starting()
	f.receive(Shell, probe.MessageID, "kernel_info_reply", `{"supported_features":["debugger"]}`, origin)
	out := f.receive(IOPub, probe.MessageID, "status", `{"execution_state":"idle"}`, origin)
	ready := findNotice(f.t, out, "ready", 2).Value.(ReadyResult)
	if ready.SessionID != f.generation+"-client" || !ready.Debugger || ready.KernelPID != 33001 || f.g.Phase() != Ready {
		f.t.Fatalf("ready = %#v", ready)
	}
}

func (f *fixture) execute(id uint64, timeout *time.Duration, now time.Time) Write {
	f.t.Helper()
	out, err := f.g.Execute(id, "run", "40+2", timeout, now)
	noError(f.t, err)
	write := onlyWrite(f.t, out)
	f.g.CompleteSend(f.lease, write.MessageID, nil, now)
	return write
}

func TestReadinessRequiresOwnParentOnBothChannels(t *testing.T) {
	for _, shellFirst := range []bool{true, false} {
		t.Run(fmt.Sprint(shellFirst), func(t *testing.T) {
			f := newFixture(t, SignalInterrupt, "ready")
			probe := f.starting()
			other := f.receive(IOPub, "unrelated", "status", `{"execution_state":"idle"}`, origin)
			findNotice(t, other, "kernel_status", 0)
			assertNoNotice(t, other, "ready")
			if _, err := f.g.Execute(4, "run", "40+2", nil, origin); err == nil {
				t.Fatal("unrelated idle enabled execution")
			}
			payload := inbound(t, probe.MessageID, "status", `{"execution_state":"busy"}`)
			payload[1] = bytes.Repeat([]byte("0"), 64)
			if bad := f.g.Receive(f.generation, f.lease, IOPub, payload, origin); len(bad) != 0 {
				t.Fatalf("bad signature applied: %#v", bad)
			}
			shell := func() []Effect {
				return f.receive(Shell, probe.MessageID, "kernel_info_reply", `{"debugger":true}`, origin)
			}
			io := func() []Effect {
				return f.receive(IOPub, probe.MessageID, "status", `{"execution_state":"idle"}`, origin)
			}
			first, second := shell, io
			if !shellFirst {
				first, second = io, shell
			}
			assertNoNotice(t, first(), "ready")
			findNotice(t, second(), "ready", 2)
		})
	}
}

func TestMatchedExecuteWaitsForOwnReplyAndIdle(t *testing.T) {
	f := newFixture(t, SignalInterrupt, "execute")
	f.ready()
	write := f.execute(4, nil, origin)
	msg, ok := authenticate(fixtureKey(), write.Frames)
	if !ok || msg.header.Session != "execute-client" || msg.header.Username != "runtimelib" ||
		msg.header.Version != "5.3" || msg.header.Type != "execute_request" || msg.parent != nil {
		t.Fatalf("outbound message = %#v", msg)
	}
	var content map[string]any
	noError(t, json.Unmarshal(msg.content, &content))
	expected := map[string]any{
		"code": "40+2", "silent": false, "store_history": true, "user_expressions": map[string]any{}, "allow_stdin": true, "stop_on_error": true,
	}
	if !reflect.DeepEqual(content, expected) {
		t.Fatalf("execute JSON = %#v", content)
	}
	assertNoNotice(t, f.receive(IOPub, write.MessageID, "status", `{"execution_state":"idle"}`, origin), "execute_done")
	assertNoNotice(t, f.receive(Shell, "older-parent", "execute_reply", `{"status":"ok","execution_count":99}`, origin), "execute_done")
	out := f.receive(IOPub, write.MessageID, "stream", `{"name":"stdout","text":"λ\n"}`, origin)
	output := findNotice(t, out, "execute_event", 4).Value.(OutputMessage)
	if output.RunID != "run" || output.Type != "stream" || !bytes.Contains(output.Content, []byte("λ")) {
		t.Fatalf("output = %#v", output)
	}
	out = f.receive(Shell, write.MessageID, "execute_reply", `{"status":"ok","execution_count":1}`, origin)
	got := findNotice(t, out, "execute_done", 4).Value.(ExecuteResult)
	if got.Status != "ok" || got.ExecutionCount != 1 {
		t.Fatalf("terminal = %#v", got)
	}
	assertNoNotice(t, f.receive(IOPub, write.MessageID, "stream", `{"text":"late"}`, origin), "execute_event")
}

func TestInterruptWaitsForRealStatusAndOwnExecuteIdle(t *testing.T) {
	f := newFixture(t, MessageInterrupt, "interrupt")
	f.ready()
	run := f.execute(4, nil, origin)
	f.receive(IOPub, run.MessageID, "status", `{"execution_state":"busy"}`, origin)
	out, err := f.g.Interrupt(5, origin)
	noError(t, err)
	interrupt := onlyWrite(t, out)
	msg, ok := authenticate(fixtureKey(), interrupt.Frames)
	if !ok || interrupt.Channel != Control || msg.header.Type != "interrupt_request" || string(msg.content) != "{}" {
		t.Fatal("invalid interrupt request")
	}
	if out := f.g.CompleteSend(f.lease, interrupt.MessageID, nil, origin); len(out) != 0 {
		t.Fatal("sent interrupt completed while busy")
	}
	assertNoNotice(t, f.receive(Control, interrupt.MessageID, "interrupt_reply", `{"status":"ok"}`, origin), "interrupt_done")
	out = f.receive(IOPub, "different-parent", "status", `{"execution_state":"idle"}`, origin)
	if got := findNotice(t, out, "interrupt_done", 5).Value.(ControlResult); !got.OK {
		t.Fatalf("interrupt = %#v", got)
	}
	assertNoNotice(t, out, "execute_done")
	f.receive(IOPub, run.MessageID, "error", `{"ename":"KeyboardInterrupt","evalue":"","traceback":[]}`, origin)
	assertNoNotice(t, f.receive(Shell, run.MessageID, "execute_reply", `{"status":"error","execution_count":1}`, origin), "execute_done")
	out = f.receive(IOPub, run.MessageID, "status", `{"execution_state":"idle"}`, origin)
	if got := findNotice(t, out, "execute_done", 4).Value.(ExecuteResult); got.Status != "error" {
		t.Fatalf("terminal = %#v", got)
	}
	out, err = f.g.Interrupt(6, origin)
	noError(t, err)
	failed := onlyWrite(t, out)
	f.receive(IOPub, "later-parent", "status", `{"execution_state":"busy"}`, origin)
	assertNoNotice(t, f.receive(IOPub, "later-parent", "status", `{"execution_state":"idle"}`, origin), "interrupt_done")
	out = f.g.CompleteSend(f.lease, failed.MessageID, errors.New("closed"), origin)
	noActions(t, out)
	got := findNotice(t, out, "interrupt_done", 6).Value.(ControlResult)
	if got.OK || got.Message != "Couldn't send interrupt_request: closed" {
		t.Fatalf("interrupt send failure = %#v", got)
	}
}

func TestStdinUsesOriginalHeaderAndSignalsOnlyKernelGroup(t *testing.T) {
	f := newFixture(t, SignalInterrupt, "input")
	f.ready()
	run := f.execute(4, nil, origin)
	f.receive(IOPub, run.MessageID, "status", `{"execution_state":"busy"}`, origin)
	out := f.receive(Stdin, run.MessageID, "input_request", `{"prompt":"fixture prompt","password":true}`, origin)
	findNotice(t, out, "input_request", 0)
	out, err := f.g.Input(5, "fixture-secret", origin)
	noError(t, err)
	reply := onlyWrite(t, out)
	msg, ok := authenticate(fixtureKey(), reply.Frames)
	if !ok || reply.Channel != Stdin || msg.parent == nil || msg.parent.MessageID != "kernel-message" || msg.parent.Session != "kernel-session" {
		t.Fatal("stdin reply lost the original input request header")
	}
	var content map[string]string
	noError(t, json.Unmarshal(msg.content, &content))
	if !reflect.DeepEqual(content, map[string]string{"value": "fixture-secret", "status": "ok"}) {
		t.Fatalf("stdin reply content = %#v", content)
	}
	assertNoNotice(t, out, "input_done")
	accepted := f.g.CompleteSend(f.lease, reply.MessageID, nil, origin)
	findNotice(t, accepted, "input_done", 0)
	findNotice(t, accepted, "input_response", 5)
	f.receive(Stdin, run.MessageID, "input_request", `{"prompt":"again","password":false}`, origin)
	out, err = f.g.Interrupt(6, origin)
	noError(t, err)
	findNotice(t, out, "input_done", 0)
	hasAction(t, out, Action{Kind: SignalKernel, Lease: f.lease})
	assertNoNotice(t, out, "interrupt_done")
	for _, effect := range out {
		if _, wrote := effect.(Write); wrote {
			t.Fatal("signal interrupt sent a control frame")
		}
	}
}

func TestTimeoutAndCancelDoNotReplayOrSignal(t *testing.T) {
	f := newFixture(t, SignalInterrupt, "timeout")
	f.ready()
	limit := time.Second
	run := f.execute(4, &limit, origin)
	f.receive(Stdin, run.MessageID, "input_request", `{"prompt":"name"}`, origin)
	if f.g.NextDeadline() != origin.Add(limit) {
		t.Fatal("wrong execute deadline")
	}
	out := f.g.Advance(origin.Add(limit))
	noActions(t, out)
	findNotice(t, out, "input_done", 0)
	timed := findNotice(t, out, "execute_failed", 4).Value.(Failure)
	if timed.Reason != "timeout" || f.g.Phase() != Ready {
		t.Fatalf("timeout = %#v phase = %s", timed, f.g.Phase())
	}
	assertNoNotice(t, f.receive(Shell, run.MessageID, "execute_reply", `{"status":"ok","execution_count":9}`, origin.Add(limit)), "execute_done")
	if _, err := f.g.Execute(4, "run", "replayed", nil, origin.Add(limit)); err == nil {
		t.Fatal("repeated request id sent an execute")
	}
	next := f.execute(5, nil, origin.Add(limit))
	out = f.g.Advance(origin.Add(4 * time.Second))
	noActions(t, out)
	assertNoNotice(t, out, "execute_failed")
	out, err := f.g.CancelWait(6, 5)
	noError(t, err)
	noActions(t, out)
	findNotice(t, out, "execute_failed", 5)
	findNotice(t, out, "cancel_wait_done", 6)
	assertNoNotice(t, f.receive(IOPub, next.MessageID, "stream", `{"text":"late"}`, origin), "execute_event")
}

func TestExplicitRestartStopsOneGenerationThenStartsAnother(t *testing.T) {
	earlier := newFixture(t, MessageInterrupt, "earlier")
	earlier.ready()
	run := earlier.execute(4, nil, origin)
	out, err := earlier.g.Stop(5, true, 0, origin)
	noError(t, err)
	shutdown := onlyWrite(t, out)
	msg, ok := authenticate(fixtureKey(), shutdown.Frames)
	if !ok || shutdown.Channel != Control || msg.header.Type != "shutdown_request" || string(msg.content) != `{"restart":true}` {
		t.Fatal("invalid explicit restart shutdown")
	}
	earlier.g.CompleteSend(earlier.lease, shutdown.MessageID, nil, origin)
	noActions(t, earlier.g.Advance(origin.Add(4*time.Second)))
	assertNoNotice(t, earlier.receive(Control, shutdown.MessageID, "shutdown_reply", `{"restart":true}`, origin), "stopped")
	out = earlier.g.Advance(origin.Add(5 * time.Second))
	hasAction(t, out, Action{Kind: CleanResources, Lease: earlier.lease, Force: true})
	findNotice(t, out, "execute_done", 4)
	assertNoNotice(t, out, "stopped")
	out = earlier.g.Cleaned(earlier.lease)
	findNotice(t, out, "stopped", 5)
	if earlier.g.Phase() != Stopped {
		t.Fatal("old generation survived cleanup")
	}
	if err := earlier.g.Start(6, 1); err == nil {
		t.Fatal("stopped generation restarted implicitly")
	}

	later := newFixture(t, MessageInterrupt, "later")
	later.ready()
	current := later.execute(4, nil, origin)
	stale := later.g.Receive(earlier.generation, later.lease, IOPub,
		inbound(t, current.MessageID, "status", `{"execution_state":"idle"}`), origin)
	if len(stale) != 0 {
		t.Fatalf("old generation reached new kernel %#v", stale)
	}
	assertNoNotice(t, later.receive(Shell, current.MessageID, "execute_reply", `{"status":"ok"}`, origin), "execute_done")
	assertNoNotice(t, later.receive(IOPub, run.MessageID, "status", `{"execution_state":"idle"}`, origin), "execute_done")
	findNotice(t, later.receive(IOPub, current.MessageID, "status", `{"execution_state":"idle"}`, origin), "execute_done", 4)
}

func TestOnePortCollisionRetryRequiresRetiringOldLease(t *testing.T) {
	f := newFixture(t, SignalInterrupt, "collision")
	old := f.starting()
	code := 1
	out := f.g.KernelExited(f.lease, &code, true)
	hasAction(t, out, Action{Kind: ReleaseAttempt, Lease: f.lease, StartID: 2})
	assertNoNotice(t, f.receive(Shell, old.MessageID, "kernel_info_reply", `{}`, origin), "ready")
	if _, err := f.g.KernelSpawned(LaunchLease{"second", 33003, 33003}, "fresh-session", strings.Repeat("cd", 32), origin); err == nil {
		t.Fatal("spawned replacement before releasing old lease")
	}
	hasAction(t, f.g.AttemptReleased(f.lease), Action{Kind: RetryPorts, StartID: 2})
	_, err := f.g.KernelSpawned(LaunchLease{"second", 33003, 33003}, "fresh-session", strings.Repeat("cd", 32), origin)
	noError(t, err)
	_, err = f.g.RegisterGroup(4, 2, "second")
	noError(t, err)
	connected, err := f.g.Connected("second", origin)
	noError(t, err)
	probe := onlyWrite(t, connected)
	if _, ok := authenticate(fixtureKey(), probe.Frames); ok {
		t.Fatal("connection key from retired attempt still signed outbound messages")
	}
	msg, ok := authenticate(strings.Repeat("cd", 32), probe.Frames)
	if !ok || msg.header.Session != "fresh-session" {
		t.Fatal("port retry missed fresh connection key or session")
	}
	out = f.g.KernelExited("second", &code, true)
	failure := findNotice(t, out, "start_failed", 2).Value.(Failure)
	if failure.Reason != "ports_taken_twice" || f.g.Phase() != Dead {
		t.Fatalf("collision classification = %#v", failure)
	}
	if out := f.g.AttemptReleased("second"); len(out) != 0 {
		t.Fatal("second collision scheduled another launch")
	}
}

func TestThreeHeartbeatMissesResetThenKillWithoutReplay(t *testing.T) {
	f := newFixture(t, SignalInterrupt, "heartbeat")
	f.ready()
	f.execute(4, nil, origin)
	start := origin
	for i := uint64(1); i <= 3; i++ {
		start = start.Add(heartbeatPeriod)
		write := onlyWrite(t, f.g.Advance(start))
		if write.Channel != Heartbeat || write.HeartbeatID != i || len(write.Frames) != 1 || string(write.Frames[0]) != "ping" {
			t.Fatalf("heartbeat wire = %#v", write)
		}
		if got := f.g.Heartbeat(f.lease, i-1, true, start); len(got) != 0 {
			t.Fatal("stale heartbeat reply affected current request")
		}
		start = start.Add(heartbeatTimeout)
		effects := f.g.Advance(start)
		if i < 3 {
			hasAction(t, effects, Action{Kind: ResetHeartbeat, Lease: f.lease})
		} else {
			hasAction(t, effects, Action{Kind: CleanResources, Lease: f.lease, Force: true})
			findNotice(t, effects, "execute_done", 4)
		}
	}
	if _, err := f.g.Execute(5, "new", "42", nil, start); err == nil || f.g.Phase() != Dead {
		t.Fatal("dead generation accepted another execute")
	}
}

func TestOnlyCurrentProbeMayCompleteReadiness(t *testing.T) {
	f := newFixture(t, SignalInterrupt, "probe")
	first := f.starting()
	clock := origin.Add(readyRound)
	next := onlyWrite(t, f.g.Advance(clock))
	if next.MessageID == first.MessageID {
		t.Fatal("probe round reused its message id")
	}
	f.g.CompleteSend(f.lease, next.MessageID, nil, clock)
	assertNoNotice(t, f.receive(Shell, first.MessageID, "kernel_info_reply", `{}`, clock), "ready")
	assertNoNotice(t, f.receive(IOPub, first.MessageID, "status", `{"execution_state":"idle"}`, clock), "ready")
	assertNoNotice(t, f.receive(IOPub, next.MessageID, "status", `{"execution_state":"idle"}`, clock), "ready")
	findNotice(t, f.receive(Shell, next.MessageID, "kernel_info_reply", `{}`, clock), "ready", 2)
}

func TestTransportLossAbortsCurrentAttemptWithoutReplay(t *testing.T) {
	f := newFixture(t, MessageInterrupt, "lost")
	f.ready()
	run := f.execute(4, nil, origin)
	f.receive(Shell, run.MessageID, "execute_reply", `{"status":"ok","execution_count":7}`, origin)
	out := f.g.TransportLost(f.lease)
	hasAction(t, out, Action{Kind: CleanResources, Lease: f.lease, Force: true})
	done := findNotice(t, out, "execute_done", 4).Value.(ExecuteResult)
	if done.Status != "dead" || done.ExecutionCount != 7 {
		t.Fatalf("transport loss = %#v", done)
	}
	assertNoNotice(t, f.g.TransportLost(f.lease), "execute_done")
	f.g.Cleaned(f.lease)
	out, err := f.g.Stop(5, true, 0, origin)
	noError(t, err)
	noActions(t, out)
	findNotice(t, out, "stopped", 5)
	if _, err := f.g.Execute(6, "new", "replayed", nil, origin); err == nil {
		t.Fatal("stopped generation accepted a replay")
	}
}
