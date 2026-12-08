package browserlive

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
)

const (
	MaxClientFrameBytes      = 256 * 1024
	MaxPasteChars            = 100000
	FrameVersion        byte = 1
)

type MouseAction string

const (
	MouseMove  MouseAction = "move"
	MouseDown  MouseAction = "down"
	MouseUp    MouseAction = "up"
	MouseWheel MouseAction = "wheel"
)

type MouseButton string

const (
	ButtonLeft    MouseButton = "left"
	ButtonMiddle  MouseButton = "middle"
	ButtonRight   MouseButton = "right"
	ButtonBack    MouseButton = "back"
	ButtonForward MouseButton = "forward"
	ButtonNone    MouseButton = "none"
)

type KeyAction string

const (
	KeyDown KeyAction = "down"
	KeyUp   KeyAction = "up"
)

type NavAction string

const (
	NavGoto    NavAction = "goto"
	NavBack    NavAction = "back"
	NavForward NavAction = "forward"
	NavReload  NavAction = "reload"
	NavStop    NavAction = "stop"
)

type ControlAction string

const (
	ControlTakeOver ControlAction = "take_over"
	ControlHandBack ControlAction = "hand_back"
)

// ClientMsg owns the validated variant's fields. Fields unused by that variant
// stay zero; the parser preserves missing/default/Option distinctions.
type ClientMsg struct {
	Type                         string
	Seq                          uint64
	Action                       string
	X, Y                         float64
	Button                       MouseButton
	Buttons, ClickCount          uint32
	DeltaX, DeltaY               float64
	Modifiers                    uint32
	Key, Code                    string
	Text                         string
	OptionalText                 *string
	KeyCode                      *uint32
	Location                     uint32
	Repeat                       bool
	SelectionStart, SelectionEnd int64
	URL                          *string
	Width, Height                uint32
	DeviceScaleFactor            *float64
	Accept                       bool
	PromptText                   *string
}

func (m ClientMsg) IsDrive() bool { return m.Type != "ack" }

var clientKinds = []string{"ack", "mouse", "key", "text", "ime", "paste", "nav", "resize", "control", "dialog"}

func req(name string, kind serdejson.Kind) serdejson.Field {
	return serdejson.Field{Name: name, Kind: kind, Required: true}
}
func def(name string, kind serdejson.Kind) serdejson.Field {
	return serdejson.Field{Name: name, Kind: kind, Default: true}
}
func opt(name string, kind serdejson.Kind) serdejson.Field {
	return serdejson.Field{Name: name, Kind: kind, Nullable: true, Default: true}
}
func enum(name string, required bool, variants ...string) serdejson.Field {
	return serdejson.Field{Name: name, Kind: serdejson.Enum, Required: required, Default: !required, Variants: variants}
}
func clientFields(kind string) []serdejson.Field {
	switch kind {
	case "ack":
		return []serdejson.Field{req("seq", serdejson.Uint64)}
	case "mouse":
		return []serdejson.Field{enum("action", true, "move", "down", "up", "wheel"), req("x", serdejson.Float64), req("y", serdejson.Float64), enum("button", false, "left", "middle", "right", "back", "forward", "none"), def("buttons", serdejson.Uint32), def("click_count", serdejson.Uint32), def("delta_x", serdejson.Float64), def("delta_y", serdejson.Float64), def("modifiers", serdejson.Uint32)}
	case "key":
		return []serdejson.Field{enum("action", true, "down", "up"), def("key", serdejson.String), def("code", serdejson.String), opt("text", serdejson.String), opt("key_code", serdejson.Uint32), def("location", serdejson.Uint32), def("repeat", serdejson.Bool), def("modifiers", serdejson.Uint32)}
	case "text", "paste":
		return []serdejson.Field{req("text", serdejson.String)}
	case "ime":
		return []serdejson.Field{req("text", serdejson.String), def("selection_start", serdejson.Int64), def("selection_end", serdejson.Int64)}
	case "nav":
		return []serdejson.Field{enum("action", true, "goto", "back", "forward", "reload", "stop"), opt("url", serdejson.String)}
	case "resize":
		return []serdejson.Field{req("width", serdejson.Uint32), req("height", serdejson.Uint32), opt("device_scale_factor", serdejson.Float64)}
	case "control":
		return []serdejson.Field{enum("action", true, "take_over", "hand_back")}
	case "dialog":
		return []serdejson.Field{req("accept", serdejson.Bool), opt("prompt_text", serdejson.String)}
	}
	return nil
}
func ParseClientMsg(text string) (ClientMsg, error) {
	if len(text) > MaxClientFrameBytes {
		return ClientMsg{}, errors.New("frame too large")
	}
	tag, e := serdejson.Parse([]byte(text), serdejson.Schema{Name: "internally tagged enum ClientMsg", StrictUnknown: true, Fields: []serdejson.Field{{Name: "type", Kind: serdejson.VariantIdentifier, Required: true, Variants: clientKinds}}})
	if e != nil {
		return ClientMsg{}, fmt.Errorf("bad frame: %s", e.Plain())
	}
	kind, err := serdejson.ParseEnum(tag["type"], clientKinds)
	if err != nil {
		return ClientMsg{}, fmt.Errorf("bad frame: %s", err)
	}
	fields := clientFields(kind)
	variant := map[string]string{"ack": "Ack", "mouse": "Mouse", "key": "Key", "text": "Text", "ime": "Ime", "paste": "Paste", "nav": "Nav", "resize": "Resize", "control": "Control", "dialog": "Dialog"}[kind]
	v, failure := serdejson.ParseContent([]byte(text), serdejson.Schema{Name: "variant ClientMsg::" + variant, Fields: fields})
	if failure != nil {
		return ClientMsg{}, fmt.Errorf("bad frame: %s", failure.Plain())
	}
	m := ClientMsg{Type: kind, Button: ButtonNone}
	get := func(name string, dest any) {
		if raw := v[name]; present(raw) {
			_ = json.Unmarshal(raw, dest)
		}
	}
	get("seq", &m.Seq)
	get("x", &m.X)
	get("y", &m.Y)
	get("buttons", &m.Buttons)
	get("click_count", &m.ClickCount)
	get("delta_x", &m.DeltaX)
	get("delta_y", &m.DeltaY)
	get("modifiers", &m.Modifiers)
	get("key", &m.Key)
	get("code", &m.Code)
	get("location", &m.Location)
	get("repeat", &m.Repeat)
	get("selection_start", &m.SelectionStart)
	get("selection_end", &m.SelectionEnd)
	get("width", &m.Width)
	get("height", &m.Height)
	get("accept", &m.Accept)
	if kind == "key" {
		get("text", &m.OptionalText)
	} else {
		get("text", &m.Text)
	}
	get("url", &m.URL)
	get("key_code", &m.KeyCode)
	get("device_scale_factor", &m.DeviceScaleFactor)
	get("prompt_text", &m.PromptText)
	for _, field := range fields {
		if field.Kind == serdejson.Enum && present(v[field.Name]) {
			s, _ := serdejson.ParseEnum(v[field.Name], field.Variants)
			if field.Name == "action" {
				m.Action = s
			} else if field.Name == "button" {
				m.Button = MouseButton(s)
			}
		}
	}
	return m, nil
}
func (m *ClientMsg) UnmarshalJSON(raw []byte) error {
	v, e := ParseClientMsg(string(raw))
	if e == nil {
		*m = v
	}
	return e
}

// ServerMsg serializes only its tagged variant and includes optional nulls.
type ServerMsg struct {
	Type                                                                                                     string
	Session                                                                                                  *LiveSessionInfo
	Cursor, DialogType, Message, DefaultPrompt, URL, Host, Reason, Status, Filename, ApprovalID, Title, Code string
	Bytes                                                                                                    *uint64
}

func ErrorMsg(code, message string) ServerMsg {
	return ServerMsg{Type: "error", Code: code, Message: message}
}
func (m ServerMsg) MarshalJSON() ([]byte, error) {
	o := orderedjson.New()
	o.Set("type", m.Type)
	switch m.Type {
	case "state":
		o.Set("session", m.Session)
	case "cursor":
		o.Set("cursor", m.Cursor)
	case "dialog":
		o.Set("dialog_type", m.DialogType)
		o.Set("message", m.Message)
		o.Set("default_prompt", m.DefaultPrompt)
		o.Set("url", m.URL)
	case "blocked":
		o.Set("host", m.Host)
		o.Set("reason", m.Reason)
	case "popup":
		o.Set("url", m.URL)
	case "download":
		o.Set("status", m.Status)
		o.Set("filename", m.Filename)
		o.Set("bytes", m.Bytes)
	case "approval":
		o.Set("approval_id", m.ApprovalID)
		o.Set("status", m.Status)
		o.Set("title", m.Title)
	case "error":
		o.Set("code", m.Code)
		o.Set("message", m.Message)
	case "closed":
		o.Set("reason", m.Reason)
	default:
		return nil, errors.New("unknown server frame")
	}
	return orderedjson.Marshal(o)
}
func (m ServerMsg) ToJSON() string {
	v, e := m.MarshalJSON()
	if e != nil {
		return `{"type":"error","code":"bad_frame","message":"encode"}`
	}
	return string(v)
}

type FrameHeader struct {
	Seq             uint64  `json:"seq"`
	Mime            string  `json:"mime"`
	Width           uint32  `json:"width"`
	Height          uint32  `json:"height"`
	DeviceWidth     float64 `json:"device_width"`
	DeviceHeight    float64 `json:"device_height"`
	PageScaleFactor float64 `json:"page_scale_factor"`
	OffsetTop       float64 `json:"offset_top"`
	ScrollX         float64 `json:"scroll_x"`
	ScrollY         float64 `json:"scroll_y"`
	Timestamp       float64 `json:"timestamp"`
}

func (h FrameHeader) MarshalJSON() ([]byte, error) {
	o := orderedjson.New()
	for _, e := range []struct {
		k string
		v any
	}{{"seq", h.Seq}, {"mime", h.Mime}, {"width", h.Width}, {"height", h.Height}, {"device_width", h.DeviceWidth}, {"device_height", h.DeviceHeight}, {"page_scale_factor", h.PageScaleFactor}, {"offset_top", h.OffsetTop}, {"scroll_x", h.ScrollX}, {"scroll_y", h.ScrollY}, {"timestamp", h.Timestamp}} {
		o.Set(e.k, e.v)
	}
	return orderedjson.Marshal(o)
}
func EncodeFrame(h FrameHeader, image []byte) []byte {
	raw, e := h.MarshalJSON()
	if e != nil {
		raw = nil
	}
	out := make([]byte, 5+len(raw)+len(image))
	out[0] = FrameVersion
	binary.BigEndian.PutUint32(out[1:5], uint32(len(raw)))
	copy(out[5:], raw)
	copy(out[5+len(raw):], image)
	return out
}
func DecodeFrame(raw []byte) (FrameHeader, []byte, bool) {
	if len(raw) < 5 || raw[0] != FrameVersion {
		return FrameHeader{}, nil, false
	}
	n := uint64(binary.BigEndian.Uint32(raw[1:5]))
	if n+5 > uint64(len(raw)) {
		return FrameHeader{}, nil, false
	}
	data := raw[5 : 5+int(n)]
	fields := []serdejson.Field{req("seq", serdejson.Uint64), req("mime", serdejson.String), req("width", serdejson.Uint32), req("height", serdejson.Uint32)}
	for _, s := range []string{"device_width", "device_height", "page_scale_factor", "offset_top", "scroll_x", "scroll_y", "timestamp"} {
		fields = append(fields, req(s, serdejson.Float64))
	}
	if _, e := serdejson.Parse(data, serdejson.Schema{Name: "FrameHeader", Fields: fields}); e != nil {
		return FrameHeader{}, nil, false
	}
	var h FrameHeader
	if json.Unmarshal(data, &h) != nil {
		return FrameHeader{}, nil, false
	}
	return h, raw[5+int(n):], true
}
func JPEGSize(data []byte) (uint32, uint32, bool) {
	if len(data) < 4 || data[0] != 255 || data[1] != 216 {
		return 0, 0, false
	}
	for i := 2; i+9 < len(data); {
		if data[i] != 255 {
			i++
			continue
		}
		m := data[i+1]
		if m == 216 || m == 1 || m >= 208 && m <= 215 || m == 255 {
			i += 2
			continue
		}
		n := int(binary.BigEndian.Uint16(data[i+2 : i+4]))
		sof := m >= 192 && m <= 195 || m >= 197 && m <= 199 || m >= 201 && m <= 203 || m >= 205 && m <= 207
		if sof {
			return uint32(binary.BigEndian.Uint16(data[i+7 : i+9])), uint32(binary.BigEndian.Uint16(data[i+5 : i+7])), true
		}
		if n < 2 {
			return 0, 0, false
		}
		i += 2 + n
	}
	return 0, 0, false
}
