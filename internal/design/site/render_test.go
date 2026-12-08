package site

import (
	"encoding/json"
	"strings"
	"testing"
)

func section(t *testing.T, raw string) Section {
	t.Helper()
	b := []byte(`{"type":"otto-site","version":1,"pages":[{"id":"home","sections":[` + raw + `]}]}`)
	var d SiteDoc
	e := json.Unmarshal(b, &d)
	if e != nil {
		t.Fatal(e)
	}
	return d.Pages[0].Sections[0]
}
func renderContext() RenderContext {
	return RenderContext{Theme: ThemeFromKit(nil), Pages: map[string]string{"tiers": "tiers.html"}, HomeHref: "index.html", Assets: map[string]string{}, Embeds: map[string]EmbedInfo{}}
}
func TestSourceEveryBlockRendersScopedSectionWithoutScripts(t *testing.T) {
	ctx := renderContext()
	for _, b := range SectionBlocks {
		s := section(t, `{"id":"s1","block":"`+b+`","props":{"heading":"Hi","headline":"Hi","logo":"acme"}}`)
		html := RenderSection(s, ctx)
		if !strings.Contains(html, `class="os-sec os-`) || strings.Contains(strings.ToLower(html), "<script") || strings.Contains(html, "data-os-") {
			t.Fatal(b, html)
		}
	}
}
func TestSourceCopyEscapedAndLinksSanitized(t *testing.T) {
	ctx := renderContext()
	s := section(t, `{"id":"hero","block":"hero/split","props":{"headline":"<script>alert(1)</script> & \"you\"","primary_label":"Go","primary_href":" JaVa\tScRiPt:alert(1)","secondary_label":"Tiers","secondary_href":"page:tiers"}}`)
	html := RenderSection(s, ctx)
	for _, v := range []string{`&lt;script&gt;alert(1)&lt;/script&gt; &amp; &quot;you&quot;`, `href="tiers.html"`, `<a class="os-btn os-btn--primary" href="#">`} {
		if !strings.Contains(html, v) {
			t.Fatal(v, html)
		}
	}
	if strings.Contains(strings.ToLower(html), "javascript:") || SafeHref("mailto:a@b.c", ctx) != "mailto:a@b.c" || SafeHref("//evil.example", ctx) != "#" || SafeSrc("http://insecure.example/a.png", ctx) != nil {
		t.Fatal("source URL policy", html)
	}
	if v := SafeVideo("https://cdn.example/v.mp4"); v == nil || *v != "https://cdn.example/v.mp4" {
		t.Fatal(v)
	}
}
func TestSourceSectionToneSpacingMotionAndBreakpoints(t *testing.T) {
	ctx := renderContext()
	s := section(t, `{"id":"cta","block":"cta/band","props":{"headline":"Start today."},"style":{"background":"token:color.ink","spacing":"xl","motion":"fade-up","min_height":"80vh"},"responsive":{"hide":["mobile"],"stack":"media-first","mobile_align":"center"}}`)
	html := RenderSection(s, ctx)
	for _, v := range []string{"os-cta--band", "os-tone-dark", "os-space-xl", "os-motion-fade-up", "os-minh-80", "os-hide-mobile", "os-stack-first", "os-malign-center", `style="--os-bg: var(--os-ink)"`} {
		if !strings.Contains(html, v) {
			t.Fatal(v, html)
		}
	}
	if RenderSection(section(t, `{"id":"x","block":"cta/band","hidden":true}`), ctx) != "" {
		t.Fatal("hidden rendered")
	}
}
func TestSourceEmbedsRenderPosterOrStandIn(t *testing.T) {
	ctx := renderContext()
	s := section(t, `{"id":"hero","block":"hero/split","props":{"headline":"Hi"},"blocks":[{"id":"card","block":"embed/3d","props":{"src":"otto://design/CARD@approved","alt":"A card"}}]}`)
	if html := RenderSection(s, ctx); !strings.Contains(html, `os-card3d__name">Your product in 3D<`) {
		t.Fatal(html)
	}
	poster := "assets/CARD-v7.png"
	seq := int64(7)
	ctx.Embeds["otto://design/CARD@approved"] = EmbedInfo{Title: "Rewards Card 3D", Seq: &seq, Policy: "follow_approved", Poster: &poster}
	html := RenderSection(s, ctx)
	if !strings.Contains(html, `<img class="os-embed-3d__poster" src="assets/CARD-v7.png" alt="A card"`) || !strings.Contains(html, "os-hero__grid--media") {
		t.Fatal(html)
	}
}
func TestSourceDocumentsTitleLangStylesheet(t *testing.T) {
	ctx := renderContext()
	doc, e := ParseSiteDoc([]byte(`{"type":"otto-site","version":1,"title":"Rewards+","settings":{"lang":"he","description":"Earn more"},"pages":[{"id":"home","title":"Home","slug":"","sections":[]},{"id":"tiers","title":"Tiers","slug":"tiers","sections":[]}]}`))
	if e != nil {
		t.Fatal(e)
	}
	home := RenderDocument(doc, 0, ctx, LinkCSS("site.css"))
	if !strings.HasPrefix(home, "<!doctype html>\n<html lang=\"he\">") {
		t.Fatal(home)
	}
	for _, v := range []string{`<title>Rewards+</title>`, `<meta name="description" content="Earn more">`, `<link rel="stylesheet" href="site.css">`} {
		if !strings.Contains(home, v) {
			t.Fatal(v, home)
		}
	}
	if PageFileName(doc, 1) != "tiers.html" || PageTitle(doc, 1) != "Tiers · Rewards+" || !strings.Contains(RenderDocument(doc, 1, ctx, InlineCSS(".os-site{}")), "<style>\n.os-site{}</style>") {
		t.Fatal("document metadata")
	}
	a, _ := json.Marshal(SplitParagraphs("a\nb\n\n  \nc"))
	if string(a) != `["a\nb","c"]` || Initials("Priya Natarajan") != "PN" {
		t.Fatal(string(a))
	}
}
