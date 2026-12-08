package httphead

import (
	"net/http"
	"net/url"
	"strings"
)

// redirectPath proposes a root-relative GET successor. The host still owns
// Location resolution, credential policy and admission at each outbound dial.
func redirectPath(status int, locations []string) string {
	switch status {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
	default:
		return ""
	}
	if len(locations) != 1 {
		return ""
	}
	location := locations[0]
	if len(location) == 0 || len(location) > 8192 || location[0] != '/' ||
		strings.HasPrefix(location, "//") || strings.ContainsAny(location, "\\#") {
		return ""
	}
	for i := 0; i < len(location); i++ {
		if location[i] < 0x21 || location[i] > 0x7e {
			return ""
		}
	}
	parsed, err := url.ParseRequestURI(location)
	if err != nil || parsed.IsAbs() || parsed.Host != "" || parsed.User != nil ||
		parsed.RequestURI() != location || strings.HasPrefix(parsed.Path, "//") || strings.Contains(parsed.Path, "\\") {
		return ""
	}
	for segment := range strings.SplitSeq(parsed.Path, "/") {
		if segment == "." || segment == ".." {
			return ""
		}
	}
	return location
}
