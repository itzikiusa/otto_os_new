// Package rooms owns ephemeral invitation views and native-only hosted contexts.
package rooms

import (
	"errors"
	"net/netip"
	"net/url"
	"strings"
	"unicode"

	whatwg "github.com/nlnwa/whatwg-url/url"
	"otto/internal/desktop/bridge"
)

type invitation struct{ URL, Origin, RoomID, Fragment string }
type parsedURL struct {
	canonical        string
	u                *url.URL
	fragment, origin string
}

func parseURL(raw string) (parsedURL, error) {
	canonical, err := whatwg.Parse(raw)
	if err != nil {
		return parsedURL{}, err
	}
	u, err := url.Parse(canonical.Href(false))
	if err != nil {
		return parsedURL{}, err
	}
	return parsedURL{canonical: canonical.Href(false), u: u, fragment: canonical.Fragment(), origin: canonical.Protocol() + "//" + canonical.Host()}, nil
}
func opaque(value string, maximum int) bool {
	if value == "" || len(value) > maximum {
		return false
	}
	for _, b := range []byte(value) {
		if b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '-' || b == '_' {
			continue
		}
		return false
	}
	return true
}
func whitespace(value string) bool {
	for _, r := range value {
		if unicode.IsSpace(r) {
			return true
		}
	}
	return false
}
func loopback(host string) bool {
	if host == "localhost" {
		return true
	}
	address, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	// Rust distinguishes an IPv6 mapped address from IPv4 loopback. Do not
	// inherit net.IP's implicit unmapping behavior at this source boundary.
	if address.Is4() {
		return address.IsLoopback()
	}
	return address == netip.IPv6Loopback()
}
func credentialOrigin(p parsedURL) bool {
	return p.u.Hostname() != "" && p.u.Hostname() != "tauri.localhost" && (p.u.Scheme == "https" || p.u.Scheme == "http" && loopback(p.u.Hostname())) && p.u.User == nil && p.u.Path == "/" && p.u.RawQuery == "" && !p.u.ForceQuery
}
func parseInvitation(raw string) (invitation, error) {
	invalid := errors.New("Use an HTTPS Otto invitation with a room ID and invitation code")
	if len(raw) > 2048 || whitespace(raw) {
		return invitation{}, invalid
	}
	p, err := parseURL(raw)
	if err != nil || !credentialOrigin(p) {
		return invitation{}, invalid
	}
	parts := strings.Split(p.fragment, "/")
	if len(parts) != 4 || parts[0] != "" || parts[1] != "room" || !opaque(parts[2], 128) || !opaque(parts[3], 512) || len(parts[3]) < 16 {
		return invitation{}, invalid
	}
	return invitation{URL: p.canonical, Origin: p.origin, RoomID: parts[2], Fragment: p.fragment}, nil
}
func allowsInvitation(invitation invitation, raw string) bool {
	p, err := parseURL(raw)
	return err == nil && p.origin == invitation.Origin && p.u.Path == "/" && p.u.RawQuery == "" && !p.u.ForceQuery && p.u.User == nil && (p.fragment == invitation.Fragment || p.fragment == "/room/"+invitation.RoomID)
}
func parseContext(origin string, credential bridge.RoomCredential) (bridge.HostRoomContext, error) {
	invalid := errors.New("Hosted room context is invalid")
	if len(origin) > 2048 || whitespace(origin) || !opaque(credential.RoomID, 128) || !opaque(credential.MemberID, 128) || !opaque(credential.Token, 512) || len(credential.Token) < 16 {
		return bridge.HostRoomContext{}, invalid
	}
	p, err := parseURL(origin)
	if err != nil || !credentialOrigin(p) || strings.Contains(p.canonical, "#") {
		return bridge.HostRoomContext{}, invalid
	}
	return bridge.HostRoomContext{Origin: p.origin, Credential: credential}, nil
}
func bundled(p parsedURL) bool {
	return p.u.Scheme == "wails" && p.u.Host == "wails" && p.u.User == nil && (p.u.Path == "/" || p.u.Path == "/index.html")
}
func numbered(label, prefix string) bool {
	suffix, ok := strings.CutPrefix(label, prefix)
	if !ok || suffix == "" {
		return false
	}
	for _, b := range []byte(suffix) {
		if b < '0' || b > '9' {
			return false
		}
	}
	return true
}
func trustedHostedCaller(label, raw string) bool {
	p, err := parseURL(raw)
	if err != nil || !bundled(p) {
		return false
	}
	host := strings.TrimPrefix(label, "otto-pane-")
	return host == "main" || numbered(host, "w") || numbered(label, "popout-")
}
func trustedInvitationCaller(label, raw string) bool {
	p, err := parseURL(raw)
	return err == nil && !strings.HasPrefix(label, "room-") && p.u.Scheme == "wails" && p.u.Hostname() == "wails"
}
func allowsHosted(room, raw string) bool {
	p, err := parseURL(raw)
	return err == nil && bundled(p) && p.u.Path == "/index.html" && p.u.RawQuery == "" && !p.u.ForceQuery && p.fragment == "/room-host/"+room
}
