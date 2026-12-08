// Package browserlive contains the daemon-owned live Chromium engine's wire
// types and pure rules. It is distinct from the native desktop's WebKit views.
package browserlive

import (
	"encoding/json"
	"errors"
	"math"
	"otto/internal/serdejson"
	"strings"
)

const SettingsKey = "browser_live"
const MaxProcesses = 4
const ProcessIdleExitSecs = 60
const MaxViewers = 8
const EphemeralProfile = "ephemeral"

type ChromeBuild string

const (
	Chrome              ChromeBuild = "chrome"
	ChromeHeadlessShell ChromeBuild = "chrome-headless-shell"
)

func ParseChromeBuild(s string) (ChromeBuild, bool) {
	b := ChromeBuild(s)
	return b, b == Chrome || b == ChromeHeadlessShell
}
func (b ChromeBuild) SupportsHeaded() bool { return b == Chrome }
func (b *ChromeBuild) UnmarshalJSON(raw []byte) error {
	s, e := serdejson.ParseEnum(raw, []string{string(Chrome), string(ChromeHeadlessShell)})
	if e == nil {
		*b = ChromeBuild(s)
	}
	return e
}

type DownloadPolicy string

const (
	DownloadBlock      DownloadPolicy = "block"
	DownloadQuarantine DownloadPolicy = "quarantine"
)

func (d *DownloadPolicy) UnmarshalJSON(raw []byte) error {
	s, e := serdejson.ParseEnum(raw, []string{"block", "quarantine"})
	if e == nil {
		*d = DownloadPolicy(s)
	}
	return e
}

type LiveSettings struct {
	Build           ChromeBuild    `json:"build"`
	Headed          bool           `json:"headed"`
	MaxSessions     uint32         `json:"max_sessions"`
	IdleTimeoutSecs uint64         `json:"idle_timeout_secs"`
	Downloads       DownloadPolicy `json:"downloads"`
}
type LiveSettingsPatch struct {
	Build           *ChromeBuild    `json:"build"`
	Headed          *bool           `json:"headed"`
	MaxSessions     *uint32         `json:"max_sessions"`
	IdleTimeoutSecs *uint64         `json:"idle_timeout_secs"`
	Downloads       *DownloadPolicy `json:"downloads"`
}

func DefaultLiveSettings() LiveSettings {
	return LiveSettings{Build: Chrome, MaxSessions: 6, IdleTimeoutSecs: 900, Downloads: DownloadQuarantine}
}
func (s LiveSettings) Validate() error {
	if s.Headed && !s.Build.SupportsHeaded() {
		return errors.New(`headed mode needs the full "chrome" build, not chrome-headless-shell`)
	}
	if s.MaxSessions < 1 || s.MaxSessions > 16 {
		return errors.New("max_sessions must be between 1 and 16")
	}
	if s.IdleTimeoutSecs < 60 || s.IdleTimeoutSecs > 86400 {
		return errors.New("idle_timeout_secs must be between 60 and 86400")
	}
	return nil
}
func (s LiveSettings) Patched(p LiveSettingsPatch) (LiveSettings, error) {
	if p.Build != nil {
		s.Build = *p.Build
	}
	if p.Headed != nil {
		s.Headed = *p.Headed
	}
	if p.MaxSessions != nil {
		s.MaxSessions = *p.MaxSessions
	}
	if p.IdleTimeoutSecs != nil {
		s.IdleTimeoutSecs = *p.IdleTimeoutSecs
	}
	if p.Downloads != nil {
		s.Downloads = *p.Downloads
	}
	return s, s.Validate()
}
func (p *LiveSettingsPatch) UnmarshalJSON(raw []byte) error {
	v, e := serdejson.Parse(raw, serdejson.Schema{Name: "LiveSettingsPatch", Fields: []serdejson.Field{{Name: "build", Kind: serdejson.Enum, Nullable: true, Variants: []string{"chrome", "chrome-headless-shell"}}, {Name: "headed", Kind: serdejson.Bool, Nullable: true}, {Name: "max_sessions", Kind: serdejson.Uint32, Nullable: true}, {Name: "idle_timeout_secs", Kind: serdejson.Uint64, Nullable: true}, {Name: "downloads", Kind: serdejson.Enum, Nullable: true, Variants: []string{"block", "quarantine"}}}})
	if e != nil {
		return e
	}
	next := LiveSettingsPatch{}
	if r := v["build"]; present(r) {
		var x ChromeBuild
		if e := json.Unmarshal(r, &x); e != nil {
			return e
		}
		next.Build = &x
	}
	if r := v["headed"]; present(r) {
		var x bool
		json.Unmarshal(r, &x)
		next.Headed = &x
	}
	if r := v["max_sessions"]; present(r) {
		var x uint32
		json.Unmarshal(r, &x)
		next.MaxSessions = &x
	}
	if r := v["idle_timeout_secs"]; present(r) {
		var x uint64
		json.Unmarshal(r, &x)
		next.IdleTimeoutSecs = &x
	}
	if r := v["downloads"]; present(r) {
		var x DownloadPolicy
		if e := json.Unmarshal(r, &x); e != nil {
			return e
		}
		next.Downloads = &x
	}
	*p = next
	return nil
}
func LiveSettingsFromStored(raw json.RawMessage) LiveSettings {
	d := DefaultLiveSettings()
	if len(raw) == 0 {
		return d
	}
	var p LiveSettingsPatch
	if json.Unmarshal(raw, &p) != nil {
		return d
	}
	next, e := d.Patched(p)
	if e != nil {
		return d
	}
	return next
}
func present(raw json.RawMessage) bool { return len(raw) > 0 && string(raw) != "null" }

type Viewport struct {
	Width             uint32  `json:"width"`
	Height            uint32  `json:"height"`
	DeviceScaleFactor float64 `json:"device_scale_factor"`
}

func DefaultViewport() Viewport { return Viewport{1280, 800, 1} }
func (v Viewport) Clamped() Viewport {
	v.Width = clampU32(v.Width, 200, 3840)
	v.Height = clampU32(v.Height, 200, 2160)
	if math.IsNaN(v.DeviceScaleFactor) || math.IsInf(v.DeviceScaleFactor, 0) {
		v.DeviceScaleFactor = 1
	} else {
		v.DeviceScaleFactor = math.Max(1, math.Min(3, v.DeviceScaleFactor))
	}
	return v
}
func clampU32(v, a, b uint32) uint32 {
	if v < a {
		return a
	}
	if v > b {
		return b
	}
	return v
}

type SessionState string

const (
	SessionStarting SessionState = "starting"
	SessionReady    SessionState = "ready"
	SessionCrashed  SessionState = "crashed"
	SessionClosed   SessionState = "closed"
)

type ControllerKind string

const (
	ControllerNone  ControllerKind = "none"
	ControllerHuman ControllerKind = "human"
	ControllerAgent ControllerKind = "agent"
)

type LiveSessionInfo struct {
	TabID            string         `json:"tab_id"`
	WorkspaceID      string         `json:"workspace_id"`
	OwnerID          string         `json:"owner_id"`
	Engine           string         `json:"engine"`
	Build            ChromeBuild    `json:"build"`
	Version          string         `json:"version"`
	Profile          string         `json:"profile"`
	Headed           bool           `json:"headed"`
	State            SessionState   `json:"state"`
	URL              string         `json:"url"`
	Title            string         `json:"title"`
	Loading          bool           `json:"loading"`
	CanGoBack        bool           `json:"can_go_back"`
	CanGoForward     bool           `json:"can_go_forward"`
	Viewport         Viewport       `json:"viewport"`
	Controller       ControllerKind `json:"controller"`
	ControllerUserID *string        `json:"controller_user_id"`
	Viewers          uint32         `json:"viewers"`
	CreatedAt        string         `json:"created_at"`
	LastActivityAt   string         `json:"last_activity_at"`
}

func ValidProfileName(s string) bool {
	if len(s) == 0 || len(s) > 40 {
		return false
	}
	for _, b := range []byte(s) {
		if !(b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '_' || b == '-') {
			return false
		}
	}
	return true
}
func SafeSegment(s string) string {
	r := []rune(s)
	if len(r) > 80 {
		r = r[:80]
	}
	var b strings.Builder
	for _, c := range r {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' {
			b.WriteRune(c)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" || strings.Trim(out, "_") == "" {
		return "_"
	}
	return out
}
