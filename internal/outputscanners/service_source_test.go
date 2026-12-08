package outputscanners

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"maps"
	"otto/internal/events"
	"otto/internal/notifications"
	"otto/internal/promptguard"
	"otto/internal/state"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

type inputRecord struct {
	id   string
	data []byte
}
type controlledManager struct {
	mu               sync.Mutex
	inputs           []inputRecord
	trails           []string
	fail             bool
	entered, release chan struct{}
}

func (m *controlledManager) Input(ctx context.Context, id string, b []byte) error {
	if m.entered != nil {
		close(m.entered)
		<-m.release
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.inputs = append(m.inputs, inputRecord{id, append([]byte(nil), b...)})
	if m.fail {
		return errors.New("controlled input failure")
	}
	return nil
}
func (m *controlledManager) RecordApprovalTrail(id, provider string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.trails = append(m.trails, id+":"+provider)
}

type noNotices struct{}

func (noNotices) Create(context.Context, notifications.NewNotice) (notifications.Notice, error) {
	return notifications.Notice{}, nil
}
func fixtureService(t *testing.T, now func() time.Time, notices Notices) (*Service, *controlledManager) {
	t.Helper()
	s, e := New(context.Background(), Options{Notifications: notices, Now: now, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(s.Close)
	m := &controlledManager{}
	s.SetManager(m)
	return s, m
}
func TestSourcePromptRuntimeDebounceInputTrailAndEndCleanup(t *testing.T) {
	now := time.Unix(1, 0)
	s, m := fixtureService(t, func() time.Time { return now }, noNotices{})
	s.OnOutput("s", "claude", []byte(strings.Repeat("\ue0b0", 700)))
	s.OnOutput("s", "claude", []byte("Do you trust the files in this folder?"))
	s.tasks.Wait()
	if len(m.inputs) != 1 || string(m.inputs[0].data) != "1\r" || len(m.trails) != 1 || m.trails[0] != "s:claude" {
		t.Fatal(m.inputs, m.trails)
	}
	s.OnOutput("s", "claude", []byte("Press Enter to continue"))
	s.tasks.Wait()
	if len(m.inputs) != 1 {
		t.Fatal("source debounce bypass")
	}
	now = now.Add(5 * time.Second)
	s.OnOutput("s", "claude", []byte("Press Enter to continue"))
	s.tasks.Wait()
	if len(m.inputs) != 2 || string(m.inputs[1].data) != "\r" {
		t.Fatal(m.inputs)
	}
	s.OnOutput("quiet", "codex", []byte("working on it"))
	if len(s.approvalTails) == 0 {
		t.Fatal("missing quiet source tail")
	}
	s.OnSessionEnd("s")
	s.OnSessionEnd("quiet")
	if len(s.approvalTails) != 0 || len(s.approved) != 0 || len(s.tails) != 0 || len(s.flagged) != 0 {
		t.Fatal("per-session state retained")
	}
	// The same durable session ID can be readopted/respawned and scans afresh.
	s.OnOutput("s", "codex", []byte("trust this directory"))
	s.tasks.Wait()
	if len(m.inputs) != 3 || string(m.inputs[2].data) != "\r" {
		t.Fatal(m.inputs)
	}
}
func TestSourcePromptFailureStillDebouncesAndNeverRecordsSuccess(t *testing.T) {
	now := time.Unix(1, 0)
	s, m := fixtureService(t, func() time.Time { return now }, noNotices{})
	m.fail = true
	s.OnOutput("s", "grok", []byte("allow these servers to start"))
	s.tasks.Wait()
	if len(m.inputs) != 1 || string(m.inputs[0].data) != "y\r" || len(m.trails) != 0 {
		t.Fatal(m.inputs, m.trails)
	}
	s.OnOutput("s", "grok", []byte("allow these servers to start"))
	s.tasks.Wait()
	if len(m.inputs) != 1 {
		t.Fatal("failed input did not source debounce")
	}
	// AuthScanner retains quiet output even when the separate PromptGuard
	// recognizes trust text. Source monitor.rs returns on no reauth hit without
	// deleting this tail. Both Grok chunks reach AuthScanner before PromptGuard
	// debounces the second attempt, so the retained tail contains both copies.
	if len(s.tails) != 1 || string(s.tails["s"]) != strings.Repeat("allow these servers to start", 2) {
		t.Fatal("source quiet Grok auth tail missing", s.tails)
	}
	type snapshot struct {
		tails, approvalTails map[string][]byte
		flagged              map[string]bool
		approved             map[string]time.Time
		streams              map[string]*streamLease
		inputs               []inputRecord
		trails               []string
	}
	cloneTails := func(tails map[string][]byte) map[string][]byte {
		out := make(map[string][]byte, len(tails))
		for id, tail := range tails {
			out[id] = append([]byte(nil), tail...)
		}
		return out
	}
	capture := func() snapshot {
		s.mu.Lock()
		defer s.mu.Unlock()
		m.mu.Lock()
		defer m.mu.Unlock()
		inputs := make([]inputRecord, len(m.inputs))
		for i, input := range m.inputs {
			inputs[i] = inputRecord{input.id, append([]byte(nil), input.data...)}
		}
		return snapshot{cloneTails(s.tails), cloneTails(s.approvalTails), maps.Clone(s.flagged), maps.Clone(s.approved), maps.Clone(s.streams), inputs, append([]string(nil), m.trails...)}
	}
	before := capture()
	s.OnOutput("shell", "shell", []byte("Please log in. trust this folder. press any key to continue"))
	s.tasks.Wait()
	after := capture()
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("shell changed scanner maps/input/trail: before=%+v after=%+v", before, after)
	}
	if len(m.inputs) != 1 || len(m.trails) != 0 || len(s.approvalTails) != 0 || len(s.flagged) != 0 {
		t.Fatal("shell scanner side effect", m.inputs, m.trails)
	}
	for _, tails := range []map[string][]byte{s.tails, s.approvalTails} {
		if _, exists := tails["shell"]; exists {
			t.Fatal("shell gained retained tail")
		}
	}
	if _, exists := s.approved["shell"]; exists {
		t.Fatal("shell gained approval mark")
	}
	if _, exists := s.streams["shell"]; exists {
		t.Fatal("shell gained stream lease")
	}
}
func TestSourceAuthRuntimeRealNoticeEventGlobalScopeAndDedupe(t *testing.T) {
	ctx := context.Background()
	store, e := state.Open(ctx, filepath.Join(t.TempDir(), "scanner.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	repo, e := notifications.New(store)
	if e != nil {
		t.Fatal(e)
	}
	bus, e := events.NewBus(16)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	notices, e := notifications.NewService(repo, bus)
	if e != nil {
		t.Fatal(e)
	}
	sub := bus.Subscribe()
	defer sub.Close()
	s, _ := fixtureService(t, nil, notices)
	s.OnOutput("quiet", "claude", []byte("working on it, you are not log"))
	s.OnOutput("flagged", "claude", []byte("Session expired. Run `claude login`"))
	s.tasks.Wait()
	if _, ok := s.tails["quiet"]; !ok || !s.flagged["flagged"] {
		t.Fatal("source state before cleanup")
	}
	rows, e := repo.List(ctx, 10, notifications.Access{})
	if e != nil || len(rows) != 1 {
		t.Fatal(rows, e)
	}
	row := rows[0]
	if row.Kind != events.NoticeKindCredential || row.Severity != events.NoticeSeverityError || row.Title != "Claude: re-authentication required" || row.Body != "An agent session detected a re-authentication prompt. Re-authenticate Claude to continue." || row.SourceKey == nil || *row.SourceKey != "session_auth:flagged" || row.Action == nil || row.Action.Kind != events.NoticeActionReauth || row.Action.Target != "claude" {
		t.Fatal(row)
	}
	recvCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	event, e := sub.Recv(recvCtx)
	notice, ok := event.(events.Notification)
	if e != nil || !ok || notice.UserID != nil || notice.Notice.ID != row.ID {
		t.Fatal(event, e)
	}
	s.OnOutput("flagged", "claude", []byte("please log in"))
	s.tasks.Wait()
	rows, e = repo.List(ctx, 10, notifications.Access{})
	if e != nil || len(rows) != 1 {
		t.Fatal(rows, e)
	}
	s.OnSessionEnd("quiet")
	s.OnSessionEnd("flagged")
	if len(s.tails) != 0 || len(s.flagged) != 0 {
		t.Fatal("source auth state retained")
	}
	s.OnOutput("flagged", "claude", []byte("please log in"))
	s.tasks.Wait()
	rows, e = repo.List(ctx, 10, notifications.Access{})
	if e != nil || len(rows) != 1 {
		t.Fatal("source key failed durable dedupe", rows, e)
	}
}
func TestSourceAuthNeedlesWholeChunkSplitMultibyteAndProviderLabels(t *testing.T) {
	// Test the same source scan helper without notices/real async effects.
	var tail []byte
	_, hit := scanAuth(&tail, []byte(strings.Repeat("\ue0b0", 200)))
	if hit || len(tail) > 256 {
		t.Fatal(hit, len(tail))
	}
	if _, hit = scanAuth(&tail, []byte("Please Sign In to continue")); !hit {
		t.Fatal("missing source multibyte-following needle")
	}
	tail = nil
	if _, hit = scanAuth(&tail, []byte("Session expired. Run `claude login`\n"+strings.Repeat(".", 8000))); !hit || len(tail) > 256 {
		t.Fatal(hit, len(tail))
	}
	tail = nil
	if _, hit = scanAuth(&tail, []byte(strings.Repeat("x", 5000)+"you are not log")); hit {
		t.Fatal("premature split match")
	}
	if got, hit := scanAuth(&tail, []byte("ged in\n")); !hit || got != "you are not logged in" {
		t.Fatal(got, hit)
	}
	for _, needle := range reauthNeedles {
		tail = nil
		if _, hit = scanAuth(&tail, []byte(strings.ToUpper(needle))); !hit {
			t.Fatal(needle)
		}
	}
}
func TestOutputScannerCloseJoinsAcceptedInputAndRejectsLateWork(t *testing.T) {
	s, m := fixtureService(t, nil, noNotices{})
	m.entered = make(chan struct{})
	m.release = make(chan struct{})
	s.OnOutput("s", "codex", []byte("trust this directory"))
	select {
	case <-m.entered:
	case <-time.After(time.Second):
		t.Fatal("input not accepted")
	}
	closed := make(chan struct{})
	go func() { defer close(closed); s.Close() }()
	select {
	case <-closed:
		t.Fatal("Close returned while input callback remained")
	case <-time.After(20 * time.Millisecond):
	}
	close(m.release)
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("Close failed join")
	}
	s.OnOutput("late", "claude", []byte("trust this folder. please log in"))
	if len(m.inputs) != 1 || len(s.tails) != 0 || len(s.approvalTails) != 0 || s.manager != nil {
		t.Fatal("closed service admitted work")
	}
}

func scanAuth(tail *[]byte, chunk []byte) (string, bool) {
	return promptguard.ScanChunk(tail, chunk, reauthNeedles, 256)
}

type capturedNotices struct {
	mu     sync.Mutex
	values []notifications.NewNotice
}

func (n *capturedNotices) Create(_ context.Context, value notifications.NewNotice) (notifications.Notice, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.values = append(n.values, value)
	return notifications.Notice{}, nil
}
func TestSourceCompositeFansOutAndPreservesProviderLabels(t *testing.T) {
	notices := &capturedNotices{}
	s, m := fixtureService(t, nil, notices)
	s.OnOutput("claude-session", "claude", []byte("Please log in. Do you trust the files in this folder?"))
	s.tasks.Wait()
	if len(notices.values) != 1 || len(m.inputs) != 1 || len(m.trails) != 1 || string(m.inputs[0].data) != "1\r" {
		t.Fatal("composite did not run both scanners", notices.values, m.inputs, m.trails)
	}
	for _, provider := range []string{"codex", "grok"} {
		s.OnOutput(provider+"-session", provider, []byte("authentication required"))
	}
	s.tasks.Wait()
	labels := map[string]string{}
	for _, v := range notices.values {
		labels[v.Action.Target] = v.Title
	}
	if labels["claude"] != "Claude: re-authentication required" || labels["codex"] != "Codex: re-authentication required" || labels["grok"] != "grok: re-authentication required" {
		t.Fatal(labels)
	}
}

func TestOutputScannerRetiredStreamCannotClearReplacementTailOrApprove(t *testing.T) {
	s, m := fixtureService(t, nil, noNotices{})
	oldOutput, oldEnd := s.BindSession("same", "claude", nil)
	oldOutput([]byte("Do you trust the fi"))
	newOutput, newEnd := s.BindSession("same", "claude", nil)
	defer newEnd()
	newOutput([]byte("Do you trust the fi"))
	oldEnd()
	oldOutput([]byte("les in this folder"))
	newOutput([]byte("les in this folder"))
	s.tasks.Wait()
	if len(m.inputs) != 1 || string(m.inputs[0].data) != "1\r" || len(m.trails) != 1 {
		t.Fatal("retired stream cleared replacement state or injected", m.inputs, m.trails)
	}
	newEnd()
	if len(s.streams) != 0 || len(s.tails) != 0 || len(s.approvalTails) != 0 || len(s.approved) != 0 || len(s.flagged) != 0 {
		t.Fatal("replacement cleanup retained state")
	}
}
func TestOutputScannerReplacementCancelsAlreadyAcceptedOldInput(t *testing.T) {
	s, m := fixtureService(t, nil, noNotices{})
	entered, release := make(chan struct{}), make(chan struct{})
	oldOutput, oldEnd := s.BindSession("same", "codex", func(ctx context.Context, b []byte) error { close(entered); <-release; return ctx.Err() })
	defer oldEnd()
	oldOutput([]byte("trust this directory"))
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("old callback not accepted")
	}
	_, newEnd := s.BindSession("same", "codex", nil)
	defer newEnd()
	close(release)
	s.tasks.Wait()
	if len(m.trails) != 0 || len(m.inputs) != 0 {
		t.Fatal("retired callback reached replacement or reported success", m.inputs, m.trails)
	}
}
