package shortcuts

import (
	"context"
	"errors"
	"os"
	"otto/internal/desktop/bridge"
	"path/filepath"
	"reflect"
	"testing"
)

type registrar struct {
	held   map[HotKey]bool
	calls  []string
	reject map[HotKey]error
	closes int
}

func (r *registrar) Register(_ context.Context, h HotKey) error {
	r.calls = append(r.calls, "register:"+h.Key)
	if err := r.reject[h]; err != nil {
		return err
	}
	if r.held == nil {
		r.held = map[HotKey]bool{}
	}
	r.held[h] = true
	return nil
}
func (r *registrar) Unregister(_ context.Context, h HotKey) error {
	r.calls = append(r.calls, "unregister:"+h.Key)
	delete(r.held, h)
	return nil
}
func (r *registrar) Close(context.Context) error { r.closes++; return nil }
func key(text string) HotKey {
	h, err := Parse(text)
	if err != nil {
		panic(err)
	}
	return h
}
func write(t *testing.T, dir, file, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}
func TestRegistrySourceDefaultsLegacyDisableAndAliases(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "snip.json", `{"shortcut":"Cmd+F18"}`)
	r := &registrar{}
	s := New(dir, r, Actions{})
	ctx := context.Background()
	rows, err := s.ShortcutsList(ctx)
	if err != nil || len(rows) != 3 || rows[0].ID != "snip" || rows[0].Accel != "Cmd+F18" || rows[1].Default != "Alt+Space" || rows[2].Accel != "" {
		t.Fatal(rows, err)
	}
	if err = s.Init(ctx); err != nil {
		t.Fatal(err)
	}
	rows, _ = s.ShortcutsList(ctx)
	if !rows[0].Active || !rows[1].Active || rows[2].Active {
		t.Fatal(rows)
	}
	r.calls = nil
	if err = s.Set(ctx, "snip", " Cmd+F18 "); err != nil || len(r.calls) != 0 {
		t.Fatal(err, r.calls)
	}
	if err = s.Set(ctx, "snip", " \t "); err != nil || r.held[key("Cmd+F18")] {
		t.Fatal(err, r.held)
	}
	rows, _ = s.ShortcutsList(ctx)
	if rows[0].Accel != "" || rows[0].Active || rows[0].Error != nil {
		t.Fatal(rows[0])
	}
	if err = s.ShortcutsReset(ctx, "snip"); err != nil {
		t.Fatal(err)
	}
	rows, _ = s.ShortcutsList(ctx)
	if rows[0].Accel != "Cmd+Ctrl+Shift+2" || !rows[0].Active {
		t.Fatal(rows[0])
	}
}
func TestRegistryOSFailureRollbackConflictAndConfigUnchanged(t *testing.T) {
	dir := t.TempDir()
	r := &registrar{reject: map[HotKey]error{}}
	s := New(dir, r, Actions{})
	ctx := context.Background()
	if err := s.Set(ctx, "snip", "Cmd+F18"); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(dir, "shortcuts.json"))
	r.calls = nil
	err := s.Set(ctx, "assistant", "Command+F18")
	if err == nil || err.Error() != `Command+F18 is already used by "Take a snip"` || len(r.calls) != 0 {
		t.Fatal(err, r.calls)
	}
	r.reject[key("Cmd+F19")] = errors.New("Unable to register hotkey: RegisterEventHotKey failed for F19")
	err = s.Set(ctx, "snip", " Cmd+F19 ")
	if err == nil || err.Error() != `could not register " Cmd+F19 ": Unable to register hotkey: RegisterEventHotKey failed for F19` {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(r.calls, []string{"unregister:F18", "register:F19", "register:F18"}) || !r.held[key("Cmd+F18")] {
		t.Fatal(r.calls, r.held)
	}
	after, _ := os.ReadFile(filepath.Join(dir, "shortcuts.json"))
	if string(after) != string(before) {
		t.Fatal("rejected registration persisted")
	}
	rows, _ := s.ShortcutsList(ctx)
	if !rows[0].Active || rows[0].Error == nil || rows[0].Accel != "Cmd+F18" {
		t.Fatal(rows[0])
	}
	if err = s.Set(ctx, "snip", "Cmd+F18"); err != nil {
		t.Fatal(err)
	}
	rows, _ = s.ShortcutsList(ctx)
	if rows[0].Error != nil {
		t.Fatal(rows[0])
	}
}
func TestRegistryParseFailureDoesNotRecordOSFailureAndBestEffortPersistence(t *testing.T) {
	dir := t.TempDir()
	r := &registrar{}
	s := New(dir, r, Actions{})
	ctx := context.Background()
	if err := s.Set(ctx, "no\nkey", "Alt+Space"); err == nil || err.Error() != `unknown shortcut id "no\nkey"` {
		t.Fatal(err)
	}
	if err := s.Set(ctx, "snip", "Ctrl+NotAKey"); err == nil {
		t.Fatal("accepted bad key")
	}
	rows, _ := s.ShortcutsList(ctx)
	if rows[0].Error != nil || len(r.calls) != 0 {
		t.Fatal(rows, r.calls)
	}
	// Source successful registration remains successful when best-effort file IO fails.
	bad := filepath.Join(dir, "not-directory")
	write(t, dir, "not-directory", "file")
	other := New(bad, r, Actions{})
	if err := other.Set(ctx, "snip", "Cmd+F17"); err != nil || !r.held[key("Cmd+F17")] {
		t.Fatal(err, r.held)
	}
}
func TestConfigMatchesSourceSerdeDefaultsDuplicatesAndLegacy(t *testing.T) {
	for _, tt := range []struct{ json, want string }{{`{}`, "Cmd+F18"}, {`[]`, "Cmd+F18"}, {`{"shortcuts":{"snip":"","snip":"Cmd+F19"}}`, "Cmd+F19"}, {`{"shortcuts":{},"shortcuts":{}}`, "Cmd+F18"}, {`{"shortcuts":{"snip":null}}`, "Cmd+F18"}, {`{"shortcuts":{"snip":""}}`, ""}, {`[{"snip":"Alt+F13"}]`, "Alt+F13"}} {
		dir := t.TempDir()
		write(t, dir, "snip.json", `{"shortcut":"Cmd+F18"}`)
		write(t, dir, "shortcuts.json", tt.json)
		s := New(dir, &registrar{}, Actions{})
		got, err := s.AccelFor(context.Background(), "snip")
		if err != nil || got != tt.want {
			t.Fatal(tt.json, got, err)
		}
	}
}
func TestDispatchSourcePressReleaseAndClosedOwner(t *testing.T) {
	ctx := context.Background()
	var events []string
	r := &registrar{}
	s := New(t.TempDir(), r, Actions{Snip: func(context.Context) error { events = append(events, "snip"); return nil }, Assistant: func(context.Context) error { events = append(events, "assistant"); return nil }, Voice: func(_ context.Context, p bool) error {
		if p {
			events = append(events, "pressed")
		} else {
			events = append(events, "released")
		}
		return nil
	}})
	if err := s.Init(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Set(ctx, "assistant.voice", "Ctrl+F19"); err != nil {
		t.Fatal(err)
	}
	for _, e := range []Event{{key("Cmd+Ctrl+Shift+2"), true}, {key("Cmd+Ctrl+Shift+2"), false}, {key("Alt+Space"), true}, {key("Alt+Space"), false}, {key("Ctrl+F19"), true}, {key("Ctrl+F19"), false}, {key("Ctrl+F20"), true}} {
		if err := s.Dispatch(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(events, []string{"snip", "assistant", "pressed", "released"}) {
		t.Fatal(events)
	}
	if err := s.Close(ctx); err != nil {
		t.Fatal(err)
	}
	before := len(events)
	if err := s.Dispatch(ctx, Event{key("Alt+Space"), true}); !errors.Is(err, bridge.ErrUnavailable) || len(events) != before {
		t.Fatal(events, err)
	}
}

func TestRollbackFailureReportsConfiguredChordInactive(t *testing.T) {
	ctx := context.Background()
	r := &registrar{reject: map[HotKey]error{}}
	s := New(t.TempDir(), r, Actions{})
	if err := s.Set(ctx, "snip", "Cmd+F18"); err != nil {
		t.Fatal(err)
	}
	r.reject[key("Cmd+F19")] = errors.New("new registration failed")
	r.reject[key("Cmd+F18")] = errors.New("rollback failed")
	if err := s.Set(ctx, "snip", "Cmd+F19"); err == nil {
		t.Fatal("accepted rejected chord")
	}
	rows, err := s.ShortcutsList(ctx)
	if err != nil || rows[0].Active || rows[0].Accel != "Cmd+F18" || rows[0].Error == nil {
		t.Fatal(rows, err)
	}
}
func TestInitContinuesPerIDAndPreservesParserVsOSDiagnosis(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "shortcuts.json", `{"shortcuts":{"snip":"BadKey","assistant":"Alt+F18","assistant.voice":"Alt+F19"}}`)
	r := &registrar{reject: map[HotKey]error{key("Alt+F18"): errors.New("native chord occupied")}}
	reported := 0
	s := New(dir, r, Actions{Error: func(error) { reported++ }})
	if err := s.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	rows, err := s.ShortcutsList(context.Background())
	if err != nil || reported != 2 || rows[0].Active || rows[0].Error != nil || rows[1].Active || rows[1].Error == nil || !rows[2].Active {
		t.Fatal(rows, err, reported)
	}
}
func TestNativeFeatureDispatchCanReenterRegistryWithoutHeldMutex(t *testing.T) {
	ctx := context.Background()
	r := &registrar{}
	var s *Service
	s = New(t.TempDir(), r, Actions{Assistant: func(ctx context.Context) error { return s.Set(ctx, "assistant.voice", "Ctrl+F19") }})
	if err := s.Init(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Dispatch(ctx, Event{key("Alt+Space"), true}); err != nil {
		t.Fatal(err)
	}
	rows, _ := s.ShortcutsList(ctx)
	if !rows[2].Active {
		t.Fatal(rows)
	}
}
