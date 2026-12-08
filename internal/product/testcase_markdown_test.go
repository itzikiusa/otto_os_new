package product

import (
	"otto/internal/productrepo"
	"strings"
	"testing"
)

func TestSourceRenderTestcasesMarkdownGroupsByCategoryAndRendersSteps(t *testing.T) {
	md := RenderTestcasesMarkdown("Login Flow", []productrepo.ProductTestcase{{Title: "Happy path login", Category: "happy", Priority: "high", StepsJSON: `{"preconditions":["User is registered"],"steps":["Open login page","Enter credentials","Click submit"],"expected":"User is logged in"}`}, {Title: "Wrong password", Category: "error", Priority: "medium", StepsJSON: `{"preconditions":["User exists"],"steps":["Enter wrong password","Click submit"],"expected":"Error message shown"}`}})
	if !strings.Contains(md, "# Test Cases — Login Flow") {
		t.Fatal(md)
	}
	happy, err := strings.Index(md, "## Happy"), strings.Index(md, "## Error")
	if happy < 0 || err < 0 || happy >= err {
		t.Fatal(md)
	}
	if !strings.Contains(md, "### Happy path login") {
		t.Fatal(md)
	}
	if !strings.Contains(md, "### Wrong password") {
		t.Fatal(md)
	}
	if !strings.Contains(md, "**Priority:** high") {
		t.Fatal(md)
	}
	if !strings.Contains(md, "- User is registered") {
		t.Fatal(md)
	}
	if !strings.Contains(md, "1. Open login page") {
		t.Fatal(md)
	}
	if !strings.Contains(md, "2. Enter credentials") {
		t.Fatal(md)
	}
	if !strings.Contains(md, "3. Click submit") {
		t.Fatal(md)
	}
	if !strings.Contains(md, "**Expected:** User is logged in") {
		t.Fatal(md)
	}
	if !strings.Contains(md, "**Expected:** Error message shown") {
		t.Fatal(md)
	}
}
func TestSourceRenderTestcasesMarkdownToleratesMalformedStepsJSON(t *testing.T) {
	md := RenderTestcasesMarkdown("My Story", []productrepo.ProductTestcase{{Title: "Edge case with bad json", Category: "edge", Priority: "low", StepsJSON: "NOT_VALID_JSON{{{"}})
	if !strings.Contains(md, "### Edge case with bad json") {
		t.Fatal(md)
	}
	if !strings.Contains(md, "## Edge") {
		t.Fatal(md)
	}
	if !strings.Contains(md, "**Priority:** low") {
		t.Fatal(md)
	}
}
func TestTestcaseMarkdownUsesDerivedSerdeDefaultsAndIgnoresUnknownAny(t *testing.T) {
	for _, raw := range []string{`{"steps":["kept"],"unknown":1e400}`, `{"steps":["kept"],"unknown":"\ud800"}`, `[[],["kept"],""]`} {
		md := RenderTestcasesMarkdown("x", []productrepo.ProductTestcase{{Title: "case", Category: "éclair", StepsJSON: raw}})
		if !strings.Contains(md, "1. kept") || !strings.Contains(md, "## éclair") {
			t.Fatal(md)
		}
	}
	for _, raw := range []string{`{"steps":null}`, `{"steps":["first"],"steps":["duplicate"]}`, `{"preconditions":["first"],"expected":3}`} {
		md := RenderTestcasesMarkdown("x", []productrepo.ProductTestcase{{Title: "case", Category: "edge", StepsJSON: raw}})
		if strings.Contains(md, "**Steps:**") || strings.Contains(md, "**Preconditions:**") {
			t.Fatal(md)
		}
	}
	md := RenderTestcasesMarkdown("x", []productrepo.ProductTestcase{{Title: "Z", Category: "zulu", OrderIdx: 0}, {Title: "B", Category: "alpha", OrderIdx: 1}, {Title: "A", Category: "alpha", OrderIdx: 1}, {Title: "H", Category: "happy"}})
	if !(strings.Index(md, "## Happy") < strings.Index(md, "## Alpha") && strings.Index(md, "## Alpha") < strings.Index(md, "## Zulu") && strings.Index(md, "### A") < strings.Index(md, "### B")) {
		t.Fatal(md)
	}
}
