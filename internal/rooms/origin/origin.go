// Package origin validates the source operator-provided room invite origin.
package origin

import (
	"otto/internal/core"
	"otto/internal/netguard"
	"strings"
)

func Valid(origin string) (string, error) {
	u, err := netguard.ParseURL(origin)
	if err != nil {
		return "", core.Error{Kind: core.Invalid, Detail: "Enter a valid room origin"}
	}
	local := u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"
	username := ""
	password := false
	if u.User != nil {
		username = u.User.Username()
		_, password = u.User.Password()
	}
	if u.Hostname() == "tauri.localhost" || (u.Scheme != "https" && !(u.Scheme == "http" && local)) || username != "" || password || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(origin, "#") || u.Path != "/" {
		return "", core.Error{Kind: core.Invalid, Detail: "Room origin must be HTTPS (or loopback HTTP), without paths or credentials"}
	}
	return u.Scheme + "://" + u.Host, nil
}
