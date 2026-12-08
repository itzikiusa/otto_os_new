package windows

import (
	"context"
	"errors"
	"math"
	"net/url"
	"strings"
)

// ViewRole is chosen by native providers, never from an invoking page's identity.
// Each local role gets a fresh controller. Invitations get neither native bridge
// nor a copied Wails configuration, including after attempted navigation.
type ViewRole string

const (
	RolePopout     ViewRole = "popout"
	RoleHostedRoom ViewRole = "hosted-room"
	RoleInvitation ViewRole = "invitation"
	RoleTray       ViewRole = "tray"
	RoleBar        ViewRole = "bar"
)

func (r ViewRole) LocalAssets() bool {
	return r == RolePopout || r == RoleHostedRoom || r == RoleTray || r == RoleBar
}
func (r ViewRole) NativeBridge() bool      { return r.LocalAssets() }
func (r ViewRole) PersistentStorage() bool { return r.LocalAssets() }
func (r ViewRole) Panel() bool             { return r == RoleTray || r == RoleBar }

type ViewSpec struct {
	Role      ViewRole `json:"role"`
	Label     string   `json:"label"`
	URL       string   `json:"url"`
	Title     string   `json:"title"`
	Width     float64  `json:"width"`
	Height    float64  `json:"height"`
	MinWidth  float64  `json:"minWidth"`
	MinHeight float64  `json:"minHeight"`
	Visible   bool     `json:"visible"`
	// Frame is optional physical geometry (popouts); default dimensions are points.
	Frame *Frame `json:"frame,omitempty"`
}
type viewPayload struct {
	ViewSpec
	Origin             string `json:"origin"`
	RoomID             string `json:"roomID"`
	InvitationFragment string `json:"invitationFragment"`
}

func roleNumbered(label, prefix string) bool {
	suffix, ok := strings.CutPrefix(label, prefix)
	if !ok || suffix == "" {
		return false
	}
	for _, digit := range suffix {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	return true
}

func NewViewSpec(role ViewRole, label, rawURL, title string) (ViewSpec, error) {
	spec := ViewSpec{Role: role, Label: label, URL: rawURL, Title: title, Width: 1100, Height: 760, MinWidth: 480, MinHeight: 360, Visible: true}
	_, err := spec.payload()
	if err != nil {
		return ViewSpec{}, err
	}
	switch role {
	case RoleTray:
		spec.Width = 360
		spec.Height = 520
		spec.MinWidth = 360
		spec.MinHeight = 520
		spec.Visible = false
	case RoleBar:
		spec.Width = 680
		spec.Height = 56
		spec.MinWidth = 360
		spec.MinHeight = 40
		spec.Visible = false
	}
	return spec, nil
}
func (s ViewSpec) payload() (viewPayload, error) {
	invalid := errors.New("native view role, identity or destination is invalid")
	p := viewPayload{ViewSpec: s}
	u, err := url.Parse(s.URL)
	if err != nil || u.User != nil || u.Opaque != "" {
		return p, invalid
	}
	switch s.Role {
	case RolePopout:
		if !roleNumbered(s.Label, "popout-") || u.RawQuery != "popout=1" || !strings.HasPrefix(u.Fragment, "/") || len(u.Fragment) < 2 {
			return p, invalid
		}
	case RoleHostedRoom:
		if !roleNumbered(s.Label, "host-room-") || u.RawQuery != "" || !strings.HasPrefix(u.Fragment, "/room-host/") {
			return p, invalid
		}
		p.RoomID = strings.TrimPrefix(u.Fragment, "/room-host/")
		if p.RoomID == "" || strings.ContainsAny(p.RoomID, "/?#") {
			return p, invalid
		}
	case RoleTray:
		if s.Label != "otto-tray" || u.RawQuery != "" || u.Fragment != "/tray" {
			return p, invalid
		}
	case RoleBar:
		if s.Label != "otto-bar" || u.RawQuery != "" || u.Fragment != "/bar" {
			return p, invalid
		}
	case RoleInvitation:
		if !roleNumbered(s.Label, "room-") || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.Path != "/" || u.RawQuery != "" {
			return p, invalid
		}
		parts := strings.Split(u.Fragment, "/")
		if len(parts) != 4 || parts[0] != "" || parts[1] != "room" || parts[2] == "" || parts[3] == "" {
			return p, invalid
		}
		p.RoomID = parts[2]
		p.InvitationFragment = u.Fragment
		p.Origin = (&url.URL{Scheme: u.Scheme, Host: strings.ToLower(u.Host)}).String()
	default:
		return p, invalid
	}
	if s.Role.LocalAssets() && (u.Scheme != "wails" || u.Host != "wails" || u.Path != "/index.html") {
		return p, invalid
	}
	for _, v := range []float64{s.Width, s.Height, s.MinWidth, s.MinHeight} {
		if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
			return p, invalid
		}
	}
	if s.Frame != nil && (s.Frame.Label != s.Label || s.Frame.W == 0 || s.Frame.H == 0) {
		return p, invalid
	}
	return p, nil
}
func (f *Factory) CreateView(ctx context.Context, spec ViewSpec) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	payload, err := spec.payload()
	if err != nil {
		return err
	}
	_, err = f.platform.execute(ctx, "create-view", payload)
	return err
}
func (f *Factory) Focus(ctx context.Context, label string) error {
	_, err := f.platform.execute(ctx, "focus", map[string]string{"label": label})
	return err
}
func (f *Factory) Navigate(ctx context.Context, label, rawURL string) error {
	_, err := f.platform.execute(ctx, "navigate", map[string]string{"label": label, "url": rawURL})
	return err
}

// Hide is idempotent for an absent native record, matching source panel hiding.
func (f *Factory) Hide(ctx context.Context, label string) error {
	_, err := f.platform.execute(ctx, "hide-window", map[string]string{"label": label})
	return err
}

// SetRoute evaluates a safely encoded hash assignment in an actual app view.
// Providers validate their own source route grammar before this host operation.
func (f *Factory) SetRoute(ctx context.Context, label, route string) error {
	_, err := f.platform.execute(ctx, "set-route", map[string]string{"label": label, "route": route})
	return err
}
