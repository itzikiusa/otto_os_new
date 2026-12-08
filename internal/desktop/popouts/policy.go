// Package popouts owns source route singletons and their separate frame store.
package popouts

import (
	"strings"
	"unicode"
)

func routeOK(route string) bool {
	if route == "" || len(route) > 512 || strings.HasPrefix(route, "/") || strings.Contains(route, "..") || route == "s" || strings.HasPrefix(route, "s/") {
		return false
	}
	module := route
	if end := strings.IndexAny(module, "/?"); end >= 0 {
		module = module[:end]
	}
	if module == "bar" || module == "tray" {
		return false
	}
	for _, b := range []byte(route) {
		if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || strings.ContainsRune("/_-.~%:=&?+,@", rune(b)) {
			continue
		}
		return false
	}
	return true
}
func normalizeRoute(route string) string {
	return strings.TrimLeft(strings.TrimLeft(strings.TrimSpace(route), "#"), "/")
}
func cleanTitle(title *string) string {
	if title == nil {
		return "Otto"
	}
	var clean strings.Builder
	kept := 0
	for _, r := range *title {
		if unicode.IsControl(r) {
			continue
		}
		if kept == 120 {
			break
		}
		clean.WriteRune(r)
		kept++
	}
	result := strings.TrimSpace(clean.String())
	if result == "" {
		return "Otto"
	}
	return result
}
