package product

import (
	"encoding/json"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"otto/internal/memory"
	"otto/internal/productrepo"
	"otto/internal/serdejson"
	"strings"
)

func memoryTruncate(value string, n int) string {
	value = strings.TrimSpace(value)
	runes := []rune(value)
	if len(runes) <= n {
		return value
	}
	keep := max(n-1, 0)
	return string(runes[:keep]) + "…"
}
func memoryTags(raw string) []string {
	if canonical, e := serdejson.ParseField([]byte(raw), serdejson.Field{Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.String}}); e == nil {
		var tags []string
		if json.Unmarshal(canonical, &tags) == nil {
			return tags
		}
	}
	tags := []string{}
	for _, tag := range strings.Split(raw, ",") {
		if tag = strings.TrimSpace(tag); tag != "" {
			tags = append(tags, tag)
		}
	}
	return tags
}
func memoryCandidate(scope memory.Scope, story *string, kind, title, body, source, ref string, confidence, salience float32) memory.NewMemory {
	m := memory.DefaultNewMemory()
	m.Scope = scope
	m.StoryID = story
	m.Kind = kind
	m.Title = title
	m.Body = body
	m.SourceKind = source
	m.SourceRef = &ref
	m.Confidence = &confidence
	m.Salience = &salience
	return m
}
func MemoryFromAnsweredQuestion(story string, q productrepo.ProductQuestion) *memory.NewMemory {
	answer := ""
	if q.Answer != nil {
		answer = strings.TrimSpace(*q.Answer)
	}
	if q.Status != "answered" || answer == "" {
		return nil
	}
	m := memoryCandidate(memory.Story, &story, "qa", memoryTruncate(q.Text, 80), "Q: "+strings.TrimSpace(q.Text)+"\nA: "+answer, "question", q.ID, .9, .6)
	return &m
}
func MemoryFromLearning(l productrepo.ProductLearning) memory.NewMemory {
	m := memoryCandidate(memory.Workspace, l.SourceStoryID, "learning", memoryTruncate(l.Title, 80), l.Body, "learning", l.ID, .8, .6)
	m.Tags = memoryTags(l.Tags)
	return m
}
func memoryLineKind(line string) string {
	lower := cases.Lower(language.Und).String(line)
	switch {
	case strings.HasPrefix(lower, "decision"), strings.HasPrefix(lower, "decided"):
		return "decision"
	case strings.HasPrefix(lower, "constraint"), strings.HasPrefix(lower, "must "), strings.HasPrefix(lower, "never "), strings.HasPrefix(lower, "cannot "):
		return "constraint"
	case strings.HasPrefix(lower, "requirement"), strings.HasPrefix(lower, "require"):
		return "requirement"
	default:
		return "fact"
	}
}
func MemoriesFromAnalysisSummary(story string, a productrepo.ProductAnalysis) []memory.NewMemory {
	items := []memory.NewMemory{}
	for _, line := range strings.Split(a.Summary, "\n") {
		text := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "-*•# "))
		if len([]rune(text)) < 8 {
			continue
		}
		items = append(items, memoryCandidate(memory.Story, &story, memoryLineKind(text), memoryTruncate(text, 80), text, "analysis", a.ID, .7, .5))
	}
	return items
}
func MemoryFromVersion(story string, v productrepo.ProductStoryVersion) *memory.NewMemory {
	body := strings.TrimSpace(v.BodyMD)
	if body == "" {
		return nil
	}
	m := memoryCandidate(memory.Story, &story, "summary", memoryTruncate(v.Title, 80), memoryTruncate(body, 1200), "version", v.ID, .6, .4)
	return &m
}
