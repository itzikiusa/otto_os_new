package product

import (
	"otto/internal/memory"
	"otto/internal/productrepo"
	"strings"
	"testing"
)

func TestSourceAnsweredQuestionBecomesQA(t *testing.T) {
	m := MemoryFromAnsweredQuestion("s1", productrepo.ProductQuestion{ID: "q1", Text: "Which currencies are supported?", Status: "answered", Answer: ptr("USD only at launch")})
	if m == nil {
		t.Fatal("answered question skipped")
	}
	if m.Kind != "qa" {
		t.Fatal(m.Kind)
	}
	if m.Scope != memory.Story {
		t.Fatal(m.Scope)
	}
	if !strings.Contains(m.Body, "USD only") {
		t.Fatal(m.Body)
	}
	if m.SourceKind != "question" {
		t.Fatal(m.SourceKind)
	}
}
func TestSourceUnansweredQuestionIsSkipped(t *testing.T) {
	if MemoryFromAnsweredQuestion("s1", productrepo.ProductQuestion{Status: "open"}) != nil {
		t.Fatal("open question retained")
	}
	if MemoryFromAnsweredQuestion("s1", productrepo.ProductQuestion{Status: "answered", Answer: ptr("   ")}) != nil {
		t.Fatal("blank answer retained")
	}
}
func TestSourceAnalysisSummaryClassifiesBullets(t *testing.T) {
	ms := MemoriesFromAnalysisSummary("s1", productrepo.ProductAnalysis{ID: "a1", Summary: "- Decision: use webhooks not polling\n- Constraint: withdrawals over 2000 need manual review\n- The rate limit is 100/min\n- ok"})
	if len(ms) != 3 {
		t.Fatal(len(ms))
	}
	has := func(kind string) bool {
		for _, m := range ms {
			if m.Kind == kind {
				return true
			}
		}
		return false
	}
	if !has("decision") {
		t.Fatal("decision missing")
	}
	if !has("constraint") {
		t.Fatal("constraint missing")
	}
	if !has("fact") {
		t.Fatal("fact missing")
	}
}
func TestMemoryExtractionUnicodeCapsTypedTagsAndSourceDefaults(t *testing.T) {
	title := strings.Repeat("é", 81)
	m := MemoryFromLearning(productrepo.ProductLearning{ID: "l", Title: title, Body: "unchanged", Tags: `[" spaced ","tag"]`, SourceStoryID: ptr("s")})
	if len([]rune(m.Title)) != 80 || !strings.HasSuffix(m.Title, "…") || m.Tags[0] != " spaced " || m.Body != "unchanged" || m.Visibility != "shared" || m.RecordType != "item" || m.Collection != "product" || m.Scope != memory.Workspace || m.Confidence == nil || *m.Confidence != float32(.8) || m.Salience == nil || *m.Salience != float32(.6) {
		t.Fatal(m)
	}
	m = MemoryFromLearning(productrepo.ProductLearning{Tags: `["bad",7]`})
	if len(m.Tags) != 2 || m.Tags[0] != `["bad"` || m.Tags[1] != `7]` {
		t.Fatal(m.Tags)
	}
	v := MemoryFromVersion("s", productrepo.ProductStoryVersion{ID: "v", Title: " V ", BodyMD: strings.Repeat("🙂", 1201)})
	if v == nil || len([]rune(v.Body)) != 1200 || !strings.HasSuffix(v.Body, "…") || v.Title != "V" || v.Confidence == nil || *v.Confidence != float32(.6) || v.Salience == nil || *v.Salience != float32(.4) {
		t.Fatal(v)
	}
	if MemoryFromVersion("s", productrepo.ProductStoryVersion{BodyMD: " \n"}) != nil {
		t.Fatal("blank version retained")
	}
}
