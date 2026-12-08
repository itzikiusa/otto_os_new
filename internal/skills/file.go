package skills

import (
	"io/fs"
	"strings"
)

// BundledFile observes an existing source asset without installing or editing it.
func BundledFile(name, relative string) (string, bool) {
	for _, segment := range strings.Split(strings.ReplaceAll(relative, "\\", "/"), "/") {
		if segment == "" || segment == "." || segment == ".." {
			return "", false
		}
	}
	categories, e := fs.ReadDir(bundled, "_assets/skills")
	if e != nil {
		return "", false
	}
	for _, category := range categories {
		if category.IsDir() {
			if b, ok := body("_assets/skills/" + category.Name() + "/" + name + "/" + relative); ok {
				return b, true
			}
		}
	}
	return "", false
}
