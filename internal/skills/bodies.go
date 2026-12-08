// Package skills exposes the copied source's compiled-in skill bodies.
package skills

import (
	"embed"
	"io/fs"
	"unicode/utf8"
)

//go:embed _assets/product-skills _assets/skills _assets/skills/review/skills-reviewer/assets/.gitkeep
var bundled embed.FS

var productNames = map[string]bool{
	"po-story-overview": true, "story-clarifying-questions": true, "story-architecture-overview": true, "story-test-cases": true,
	"jira-story-writer": true, "rfc-writer": true, "story-task-breakdown": true, "grill": true,
	"db-mysql": true, "db-mongodb": true, "db-clickhouse": true, "db-redis": true,
}

func body(path string) (string, bool) {
	raw, e := bundled.ReadFile(path)
	if e != nil || !utf8.Valid(raw) {
		return "", false
	}
	return string(raw), true
}

func ProductBody(name string) (string, bool) {
	if !productNames[name] {
		return "", false
	}
	return body("_assets/product-skills/" + name + "/SKILL.md")
}

func BundledBody(name string) (string, bool) {
	categories, e := fs.ReadDir(bundled, "_assets/skills")
	if e != nil {
		return "", false
	}
	for _, category := range categories {
		if !category.IsDir() {
			continue
		}
		entries, e := fs.ReadDir(bundled, "_assets/skills/"+category.Name())
		if e != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() && entry.Name() == name {
				return body("_assets/skills/" + category.Name() + "/" + name + "/SKILL.md")
			}
		}
	}
	return "", false
}
