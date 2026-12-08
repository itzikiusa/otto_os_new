package designhall

import (
	"strings"
	"testing"
)

func siteIssuesText(t *testing.T, s string) string {
	return strings.Join(SiteIssues(parsed(t, s)), "\n")
}
func TestSiteStoredDefaultAndRealPageValid(t *testing.T) {
	for _, s := range []string{`{"type":"otto-site","version":1}`, `{"type":"otto-site","version":1,"pages":[{"id":"home","sections":[{"id":"hero","block":"hero/split","props":{"headline":"Every purchase moves you up.","primary_href":"page:tiers","secondary_href":"https://acme.example","trust":"★ 4.8"},"style":{"background":"token:color.surface-alt","spacing":"l","motion":"fade-up"},"responsive":{"hide":["mobile"],"stack":"media-first"},"blocks":[{"id":"card","block":"embed/3d","props":{"src":"otto://design/CARD@approved","auto_rotate":true}}]},{"id":"faq","block":"faq/accordion","derived_from":"otto://design/SITE2@v12#faq","blocks":[{"id":"q1","block":"item/faq","props":{"question":"Free?","answer":"Yes."}}]},{"id":"foot","block":"footer/simple","props":{"links":[{"label":"Privacy","href":"#"},{"label":"Mail","href":"mailto:a@b.c"}]}}]}]}`} {
		if e := ValidateSite(parsed(t, s)); e != nil {
			t.Error(e)
		}
	}
}
func TestSiteLooseDocumentsStillSave(t *testing.T) {
	s := `{"type":"otto-site","brand":"otto://design/KIT","pages":[{"id":"home","sections":[{"id":"hero","props":{"src":"otto://design/CARD@approved","bg":"token:color.primary"}},{"id":"faq","props":{"href":"otto://design/MISSING01"}},{"id":"bad","props":{"href":"otto://design/CARD@v9"}}]}]}`
	if got := siteIssuesText(t, s); got != "" {
		t.Fatal(got)
	}
	if siteIssuesText(t, `{"type":"otto-site","version":2}`) == "" {
		t.Fatal("future version")
	}
}
func TestSiteStructureIDsBlocksEnums(t *testing.T) {
	bad := SiteIssues(parsed(t, `{"type":"nope","version":2}`))
	if len(bad) < 2 || !strings.HasPrefix(bad[0], "type:") || !strings.HasPrefix(bad[1], "version:") {
		t.Fatal(bad)
	}
	got := siteIssuesText(t, `{"type":"otto-site","pages":[{"id":"home","sections":[{"id":"a","block":"cta/band"},{"id":"a","block":"hero/fancy"}]}]}`)
	if !strings.Contains(got, `duplicate id "a"`) || !strings.Contains(got, `sections[1].block: unknown section block "hero/fancy"`) {
		t.Fatal(got)
	}
	got = siteIssuesText(t, `{"type":"otto-site","pages":[{"id":"home","sections":[{"id":"s","block":"cta/band","style":{"background":"red","motion":"spin","spacing":"xxl"},"responsive":{"hide":["watch"]}}]}]}`)
	for _, p := range []string{"style.background", "style.motion", "style.spacing", "responsive.hide"} {
		if !strings.Contains(got, p) {
			t.Error(p, got)
		}
	}
	got = siteIssuesText(t, `{"type":"otto-site","version":1,"pages":[{"id":"a","slug":""},{"id":"b","slug":"Tiers!"},{"id":"c","slug":"index"},{"id":"d","slug":"faq"},{"id":"e","slug":"faq"}]}`)
	for _, p := range []string{"pages[1].slug", "pages[2].slug", "duplicate slug"} {
		if !strings.Contains(got, p) {
			t.Error(p, got)
		}
	}
}
func TestSiteUnsafeURLsRefusedWithPath(t *testing.T) {
	v := parsed(t, `{"type":"otto-site","pages":[{"id":"home","sections":[{"id":"h","block":"hero/centered","props":{"primary_href":" java\tscript:alert(1)","secondary_href":"//evil.example"},"blocks":[{"id":"img","block":"embed/image","props":{"src":"data:text/html;base64,PHNjcmlwdD4="}}]},{"id":"v","block":"media/video","props":{"src":"http://insecure.example/v.mp4","poster":"data:image/png;base64,iVBORw0KGgo="}},{"id":"f","block":"footer/simple","props":{"links":[{"label":"x","href":"vbscript:x"}]}}]}]}`)
	got := strings.Join(SiteIssues(v), "\n")
	for _, p := range []string{"props.primary_href: the javascript: scheme", "props.secondary_href: the protocol-relative", "blocks[0].props.src", "sections[1].props.src: the http: scheme", "links[0].href"} {
		if !strings.Contains(got, p) {
			t.Error(p, got)
		}
	}
	if strings.Contains(got, "props.poster") || ValidateSite(v) == nil {
		t.Fatal(got)
	}
}
func TestSiteSchemeAndDataImageHelpers(t *testing.T) {
	for _, c := range [][2]string{{"HTTPS://x", "https"}, {"/tiers", ""}, {"#faq", ""}, {"tiers.html", ""}, {"//cdn", "//"}} {
		if got := siteScheme(c[0]); got != c[1] {
			t.Error(c, got)
		}
	}
	if !IsDataImage("data:image/webp;base64,UklGRg==") || IsDataImage("data:image/svg+xml;base64,PHN2Zz4=") {
		t.Fatal("data image")
	}
}
func TestSiteRejectsCollidingPageRoutes(t *testing.T) {
	for _, pages := range []string{`[{"id":"home"},{"id":"faq"},{"id":"contact","slug":"faq"}]`, `[{"id":"home"},{"id":"index"}]`, `[{"id":"home","slug":"welcome"},{"id":"welcome"}]`} {
		if ValidateSite(parsed(t, `{"type":"otto-site","version":1,"pages":`+pages+`}`)) == nil {
			t.Error(pages)
		}
	}
	if e := ValidateSite(parsed(t, `{"type":"otto-site","version":1,"pages":[{"id":"home"},{"id":"faq","slug":"faq"}]}`)); e != nil {
		t.Fatal(e)
	}
}
func TestSiteBackgroundHexDoesNotTrimUnlikeBrandHelper(t *testing.T) {
	if NormalizeHex(" #abc ") == nil {
		t.Fatal("brand helper trims")
	}
	if got := siteIssuesText(t, `{"type":"otto-site","pages":[{"id":"home","sections":[{"id":"s","style":{"background":"#fff   "}}]}]}`); !strings.Contains(got, "style.background") {
		t.Fatal("source site is_hex_color does not trim", got)
	}
}
