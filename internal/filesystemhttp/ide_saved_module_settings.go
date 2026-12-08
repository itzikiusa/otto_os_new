package filesystemhttp

import (
	"maps"
	"slices"
	"strings"
	"unicode"
)

// Reserved project settings are stored in the environment column as named
// JSON records. Expose only the typed fields consumed by launch planning.
func (env *ideSavedEnvironment) applySavedModuleSettings(key, raw string) {
	switch key {
	case "__otto_module_sdks__":
		if saved := decodeIDEJSON(raw, map[string]string(nil)); saved != nil {
			out := make(map[string]string, len(saved))
			for _, path := range slices.Sorted(maps.Keys(saved)) {
				module := cleanIDESavedModuleKey(path)
				if sdk := strings.TrimSpace(saved[path]); module != "" && sdk != "" {
					out[module] = sdk
				}
			}
			env.ModuleSDKs = out
		}
	case "__otto_go_build_tags__":
		if saved := decodeIDEJSON(raw, []string(nil)); saved != nil {
			env.GoBuildTags, _ = validateIDESavedGoTags(saved)
		}
	case "__otto_module_go_build_tags__":
		if saved := decodeIDEJSON(raw, map[string][]string(nil)); saved != nil {
			env.ModuleGoBuildTags = validateIDESavedModuleGoTags(saved)
		}
	}
}

func cleanIDESavedModuleKey(key string) string {
	return strings.TrimRight(strings.TrimSpace(key), "/")
}

func validateIDESavedModuleGoTags(saved map[string][]string) map[string][]string {
	out := make(map[string][]string, len(saved))
	for _, path := range slices.Sorted(maps.Keys(saved)) {
		module := cleanIDESavedModuleKey(path)
		if module == "" {
			continue
		}
		tags, valid := validateIDESavedGoTags(saved[path])
		if !valid {
			return map[string][]string{}
		}
		// An empty list explicitly clears inherited tags for this module.
		out[module] = tags
	}
	return out
}

func validateIDESavedGoTags(saved []string) ([]string, bool) {
	out := []string{}
	for _, entry := range saved {
		tags := strings.FieldsFunc(entry, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
		for _, tag := range tags {
			if len(tag) > 64 || tag[0] == '-' || strings.ContainsFunc(tag, func(r rune) bool {
				return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
					r == '_' || r == '.' || r == '-')
			}) {
				return []string{}, false
			}
			if !slices.Contains(out, tag) {
				if len(out) == 32 {
					return []string{}, false
				}
				out = append(out, tag)
			}
		}
	}
	return out, true
}
