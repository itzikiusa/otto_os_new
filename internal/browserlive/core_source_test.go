package browserlive

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"
)

func eq(t *testing.T, a, b any) {
	t.Helper()
	if a != nil && reflect.ValueOf(a).Kind() == reflect.Pointer && reflect.ValueOf(a).IsNil() {
		a = nil
	}
	if b != nil && reflect.ValueOf(b).Kind() == reflect.Pointer && reflect.ValueOf(b).IsNil() {
		b = nil
	}
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("got %#v want %#v", a, b)
	}
}
func yes(t *testing.T, b bool) {
	t.Helper()
	if !b {
		t.Fatal("source predicate failed")
	}
}
func sp(v string) *string   { return &v }
func bp(v bool) *bool       { return &v }
func up(v uint32) *uint32   { return &v }
func u64p(v uint64) *uint64 { return &v }
func TestSourceBuildNames(t *testing.T) {
	for _, b := range []ChromeBuild{Chrome, ChromeHeadlessShell} {
		v, e := json.Marshal(b)
		eq(t, e, nil)
		eq(t, string(v), `"`+string(b)+`"`)
		p, ok := ParseChromeBuild(string(b))
		yes(t, ok)
		eq(t, p, b)
	}
	_, ok := ParseChromeBuild("chromium")
	yes(t, !ok)
}
func TestSourceSettings(t *testing.T) {
	d := DefaultLiveSettings()
	eq(t, d.Build, Chrome)
	yes(t, !d.Headed)
	eq(t, d.Validate(), nil)
	_, e := d.Patched(LiveSettingsPatch{Build: buildp(ChromeHeadlessShell), Headed: bp(true)})
	yes(t, e != nil)
	s, e := d.Patched(LiveSettingsPatch{Headed: bp(true)})
	eq(t, e, nil)
	yes(t, s.Headed)
	_, e = d.Patched(LiveSettingsPatch{MaxSessions: up(0)})
	yes(t, e != nil)
	_, e = d.Patched(LiveSettingsPatch{IdleTimeoutSecs: u64p(5)})
	yes(t, e != nil)
}
func buildp(v ChromeBuild) *ChromeBuild { return &v }
func TestSourceStoredSettings(t *testing.T) {
	d := DefaultLiveSettings()
	for _, b := range []string{"", `"garbage"`, `{"build":"chrome-headless-shell","headed":true}`} {
		eq(t, LiveSettingsFromStored(json.RawMessage(b)), d)
	}
	eq(t, LiveSettingsFromStored(json.RawMessage(`{"build":"chrome-headless-shell"}`)).Build, ChromeHeadlessShell)
}
func TestSourceViewport(t *testing.T) {
	v := (Viewport{Width: 10, Height: 99999, DeviceScaleFactor: math.NaN()}).Clamped()
	eq(t, v.Width, uint32(200))
	eq(t, v.Height, uint32(2160))
	eq(t, v.DeviceScaleFactor, float64(1))
}
func TestSourceProfileNames(t *testing.T) {
	for _, v := range []string{"ephemeral", "work-1_a"} {
		yes(t, ValidProfileName(v))
	}
	for _, v := range []string{"", "../x", "Work", strings.Repeat("a", 41)} {
		yes(t, !ValidProfileName(v))
	}
	eq(t, SafeSegment("../../etc"), "______etc")
	eq(t, SafeSegment(""), "_")
	eq(t, SafeSegment("01HX-ab_c"), "01HX-ab_c")
}
func TestSourceFirstHuman(t *testing.T) {
	l := ControlLock{}
	eq(t, l.Kind(), ControllerNone)
	b, e := l.HumanInput("u1")
	eq(t, b, true)
	eq(t, e, nil)
	b, e = l.HumanInput("u1")
	eq(t, b, false)
	eq(t, e, nil)
	eq(t, l.Kind(), ControllerHuman)
	b, e = l.HumanInput("u2")
	eq(t, b, true)
	eq(t, e, nil)
	eq(t, l.HumanUser(), sp("u2"))
}
func TestSourceTakeOver(t *testing.T) {
	l := ControlLock{}
	b, e := l.AgentAcquire()
	eq(t, b, true)
	eq(t, e, nil)
	_, e = l.HumanInput("u1")
	yes(t, errors.Is(e, ErrNotDriver))
	yes(t, l.TakeOver("u1"))
	yes(t, l.AgentWaiting())
	b, e = l.HumanInput("u1")
	eq(t, b, false)
	eq(t, e, nil)
	_, e = l.AgentAcquire()
	yes(t, errors.Is(e, ErrAgentPaused))
	yes(t, !l.AgentDrives())
	yes(t, l.HandBack())
	yes(t, l.AgentDrives())
	yes(t, !l.AgentWaiting())
}
func TestSourceHandBack(t *testing.T) {
	l := ControlLock{}
	l.TakeOver("u1")
	yes(t, l.HandBack())
	eq(t, l.Kind(), ControllerNone)
	yes(t, !l.HandBack())
}
func TestSourceHumanLeft(t *testing.T) {
	l := ControlLock{}
	l.TakeOver("u1")
	yes(t, !l.HumanLeft("u2"))
	yes(t, l.HumanLeft("u1"))
	eq(t, l.Kind(), ControllerNone)
}
func TestSourceAgentRelease(t *testing.T) {
	l := ControlLock{}
	l.TakeOver("u1")
	l.AgentAcquire()
	yes(t, l.AgentWaiting())
	yes(t, !l.AgentRelease())
	yes(t, !l.AgentWaiting())
	yes(t, l.HandBack())
	eq(t, l.Kind(), ControllerNone)
}
func TestSourceWindowLatest(t *testing.T) {
	now := time.Unix(10, 0)
	f := ViewerFlow[string]{}
	v, ok := f.Offer(1, "f1", now)
	eq(t, v, "f1")
	yes(t, ok)
	v, ok = f.Offer(2, "f2", now)
	eq(t, v, "f2")
	yes(t, ok)
	_, ok = f.Offer(3, "f3", now)
	yes(t, !ok)
	_, ok = f.Offer(4, "f4", now)
	yes(t, !ok)
	v, ok = f.Ack(1, now.Add(50*time.Millisecond))
	eq(t, v, "f4")
	yes(t, ok)
	_, ok = f.Ack(1, now)
	yes(t, !ok)
	sent, drop := f.TakeCounters()
	eq(t, sent, uint64(3))
	eq(t, drop, uint64(1))
}
func TestSourceNeverAck(t *testing.T) {
	f := ViewerFlow[uint64]{}
	sent := 0
	for s := uint64(1); s <= 100; s++ {
		if _, ok := f.Offer(s, s, time.Time{}); ok {
			sent++
		}
	}
	eq(t, sent, Window)
}
func TestSourceCumulativeAck(t *testing.T) {
	n := time.Unix(10, 0)
	f := ViewerFlow[uint64]{}
	f.Offer(1, 1, n)
	f.Offer(2, 2, n)
	_, ok := f.Ack(2, n.Add(100*time.Millisecond))
	yes(t, !ok)
	yes(t, f.HasCapacity())
	yes(t, math.Abs(*f.RTTMillis()-100) < 1)
	_, ok = f.Ack(99, n)
	yes(t, !ok)
}
func TestSourceAdaptiveRecovery(t *testing.T) {
	n := time.Unix(10, 0)
	a := NewAdaptive(n)
	eq(t, a.Params(), Levels[StartLevel])
	a.Observe(fp(900), 10, 0)
	_, ok := a.Decide(n.Add(time.Second))
	yes(t, !ok)
	a.Observe(fp(900), 10, 0)
	n1 := n.Add(4 * time.Second)
	p, ok := a.Decide(n1)
	yes(t, ok)
	eq(t, p, Levels[StartLevel+1])
	a.Observe(fp(40), 30, 0)
	_, ok = a.Decide(n1.Add(4 * time.Second))
	yes(t, !ok)
	a.Observe(fp(40), 30, 0)
	p, ok = a.Decide(n1.Add(7 * time.Second))
	yes(t, ok)
	eq(t, p, Levels[StartLevel])
}
func fp(v float64) *float64 { return &v }
func TestSourceAdaptiveSaturates(t *testing.T) {
	n := time.Time{}
	a := NewAdaptive(n)
	for range 10 {
		n = n.Add(4 * time.Second)
		a.Observe(fp(50), 2, 8)
		a.Decide(n)
	}
	eq(t, a.Level(), len(Levels)-1)
	n = n.Add(10 * time.Second)
	_, ok := a.Decide(n)
	yes(t, !ok)
}
func TestSourceEveryClientFrame(t *testing.T) {
	cases := []string{`{"type":"ack","seq":3}`, `{"type":"mouse","action":"down","x":1,"y":2,"button":"left","buttons":1,"click_count":1,"modifiers":8}`, `{"type":"mouse","action":"wheel","x":1,"y":2,"delta_y":120}`, `{"type":"key","action":"down","key":"a","code":"KeyA","text":"a"}`, `{"type":"text","text":"日本"}`, `{"type":"ime","text":"にほ","selection_start":2,"selection_end":2}`, `{"type":"paste","text":"x"}`, `{"type":"nav","action":"goto","url":"https://example.com/"}`, `{"type":"nav","action":"back"}`, `{"type":"resize","width":800,"height":600,"device_scale_factor":2}`, `{"type":"control","action":"take_over"}`, `{"type":"dialog","accept":true,"prompt_text":"ok"}`}
	for _, c := range cases {
		m, e := ParseClientMsg(c)
		eq(t, e, nil)
		eq(t, m.IsDrive(), !strings.Contains(c, `"ack"`))
	}
	_, e := ParseClientMsg(`{"type":"eval","js":"alert(1)"}`)
	yes(t, e != nil)
	_, e = ParseClientMsg(strings.Repeat("x", MaxClientFrameBytes+1))
	yes(t, e != nil)
}
func TestSourceServerFrames(t *testing.T) {
	eq(t, (ServerMsg{Type: "blocked", Host: "10.0.0.1", Reason: "ssrf"}).ToJSON(), `{"type":"blocked","host":"10.0.0.1","reason":"ssrf"}`)
	yes(t, strings.HasPrefix(ErrorMsg("not_driver", "take over first").ToJSON(), `{"type":"error","code":"not_driver"`))
	eq(t, (ServerMsg{Type: "closed", Reason: "idle"}).ToJSON(), `{"type":"closed","reason":"idle"}`)
}
func TestSourceBinaryRoundTrip(t *testing.T) {
	h := FrameHeader{Seq: 7, Mime: "image/jpeg", Width: 640, Height: 400, DeviceWidth: 1280, DeviceHeight: 800, PageScaleFactor: 1, ScrollY: 12.5, Timestamp: 1.5}
	b := EncodeFrame(h, []byte("\xff\xd8jpeg"))
	eq(t, b[0], byte(FrameVersion))
	back, img, ok := DecodeFrame(b)
	yes(t, ok)
	eq(t, back, h)
	eq(t, img, []byte("\xff\xd8jpeg"))
	_, _, ok = DecodeFrame(b[:3])
	yes(t, !ok)
	b[0] = 9
	_, _, ok = DecodeFrame(b)
	yes(t, !ok)
}
func TestSourceJPEGSize(t *testing.T) {
	j := append([]byte{0xff, 0xd8, 0xff, 0xe0, 0, 0x10}, make([]byte, 14)...)
	j = append(j, 0xff, 0xc0, 0, 0x11, 8, 1, 0x90, 2, 0x80, 3)
	j = append(j, make([]byte, 12)...)
	w, h, ok := JPEGSize(j)
	yes(t, ok)
	eq(t, w, uint32(640))
	eq(t, h, uint32(400))
	_, _, ok = JPEGSize([]byte("not a jpeg"))
	yes(t, !ok)
}
func TestSourceMouseMap(t *testing.T) {
	c := Mouse(MouseDown, 10.5, 20, ButtonLeft, 1, 2, 0, 0, ModShift)
	eq(t, c.Method, "Input.dispatchMouseEvent")
	eq(t, c.Params["type"], "mousePressed")
	eq(t, c.Params["button"], "left")
	eq(t, c.Params["clickCount"], uint32(2))
	eq(t, c.Params["modifiers"], uint32(8))
	c = Mouse(MouseWheel, 1, 1, ButtonNone, 0, 0, 0, 1e9, 0)
	eq(t, c.Params["type"], "mouseWheel")
	eq(t, c.Params["deltaY"], float64(10000))
	_, ok := c.Params["clickCount"]
	yes(t, !ok)
	c = Mouse(MouseMove, math.NaN(), -5, ButtonNone, 0, 0, 0, 0, 255)
	eq(t, c.Params["x"], float64(0))
	eq(t, c.Params["y"], float64(0))
	eq(t, c.Params["modifiers"], uint32(15))
}
func TestSourcePrintableKey(t *testing.T) {
	c := Key(KeyDown, "a", "KeyA", sp("a"), nil, 0, false, 0)
	eq(t, c.Params["type"], "keyDown")
	eq(t, c.Params["text"], "a")
	eq(t, c.Params["windowsVirtualKeyCode"], uint32(65))
	c = Key(KeyUp, "a", "KeyA", sp("a"), nil, 0, false, 0)
	eq(t, c.Params["type"], "keyUp")
	_, ok := c.Params["text"]
	yes(t, !ok)
}
func TestSourceNonPrintingKey(t *testing.T) {
	c := Key(KeyDown, "Enter", "Enter", nil, nil, 0, false, 0)
	eq(t, c.Params["type"], "keyDown")
	eq(t, c.Params["text"], "\r")
	eq(t, c.Params["windowsVirtualKeyCode"], uint32(13))
	c = Key(KeyDown, "ArrowLeft", "ArrowLeft", nil, nil, 0, false, 0)
	eq(t, c.Params["type"], "rawKeyDown")
	eq(t, c.Params["windowsVirtualKeyCode"], uint32(37))
}
func TestSourceEditingShortcut(t *testing.T) {
	c := Key(KeyDown, "a", "KeyA", sp("a"), nil, 0, false, ModMeta)
	eq(t, c.Params["type"], "rawKeyDown")
	_, ok := c.Params["text"]
	yes(t, !ok)
	eq(t, c.Params["commands"], []string{"selectAll"})
	c = Key(KeyDown, "z", "KeyZ", nil, nil, 0, false, ModCtrl|ModShift)
	eq(t, c.Params["commands"], []string{"redo"})
	eq(t, EditingCommand("KeyA", ModMeta|ModAlt), nil)
	eq(t, EditingCommand("KeyA", 0), nil)
}
func TestSourceVirtualKeys(t *testing.T) {
	for s, v := range map[string]uint32{"KeyZ": 90, "Digit0": 48, "Numpad7": 103, "F12": 123, "Backspace": 8} {
		eq(t, VirtualKeyCode(s), up(v))
	}
	eq(t, VirtualKeyCode("F99"), nil)
	eq(t, VirtualKeyCode("IntlRo"), nil)
}
func TestSourceTextIME(t *testing.T) {
	c := InsertText(strings.Repeat("x", MaxPasteChars+50))
	eq(t, c.Method, "Input.insertText")
	eq(t, len(c.Params["text"].(string)), MaxPasteChars)
	c = IMEComposition("にほ", 5, -1)
	eq(t, c.Method, "Input.imeSetComposition")
	eq(t, c.Params["selectionStart"], int64(2))
	eq(t, c.Params["selectionEnd"], int64(0))
}
func TestSourceCursor(t *testing.T) {
	eq(t, NormalizeCursor("pointer"), "pointer")
	eq(t, NormalizeCursor("url(x.png) 2 2, pointer"), "pointer")
	eq(t, NormalizeCursor("e-resize"), "ew-resize")
	eq(t, NormalizeCursor("something-odd"), "default")
	yes(t, strings.Contains(CursorProbeExpr(1, math.Inf(1)), "elementFromPoint(1,0)"))
}
