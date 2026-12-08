// Package mimeguess preserves the pinned Rust mime_guess primary mapping,
// independently of mutable host MIME registrations.
package mimeguess

import (
	"golang.org/x/text/cases"
	"strings"
)

// ExtensionCount exposes the source inventory without exporting its map.
func ExtensionCount() int { return len(primaryMIMETypes) }
func ForPath(path string) string {
	file := path[strings.LastIndexByte(path, '/')+1:]
	dot := strings.LastIndexByte(file, '.')
	if dot <= 0 || dot == len(file)-1 {
		return "application/octet-stream"
	}
	extension := cases.Fold().String(file[dot+1:])
	if media, ok := primaryMIMETypes[extension]; ok {
		return strings.ToLower(media)
	}
	return "application/octet-stream"
}
