package site

import (
	"encoding/json"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"otto/internal/designhall"
	"otto/internal/serdejson"
	"strconv"
	"strings"
)

type EmbedInfo struct {
	Title  string
	Seq    *int64
	Policy string
	Poster *string
	Broken bool
}
type RenderContext struct {
	Theme    Theme
	Pages    map[string]string
	HomeHref string
	Assets   map[string]string
	Embeds   map[string]EmbedInfo
}
type CSS struct {
	link   string
	inline *string
}

func LinkCSS(href string) CSS   { return CSS{link: href} }
func InlineCSS(text string) CSS { return CSS{inline: &text} }
func Esc(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;", "'", "&#39;").Replace(s)
}
func EscLines(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(Esc(s), "\r\n", "<br>"), "\n", "<br>")
}
func probe(s string) string {
	return lowerASCII(strings.Map(func(c rune) rune {
		if c <= 0x20 {
			return -1
		}
		return c
	}, s))
}
func hasScheme(s string) bool {
	if s == "" || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for _, c := range s[1:] {
		if c == ':' {
			return true
		}
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '+' || c == '.' || c == '-') {
			return false
		}
	}
	return false
}
func SafeHref(raw string, ctx RenderContext) string {
	s := trim(raw)
	if s == "" {
		return "#"
	}
	if id, ok := strings.CutPrefix(s, "page:"); ok {
		if href, ok := ctx.Pages[id]; ok {
			return href
		}
		return "#"
	}
	p := probe(s)
	for _, prefix := range []string{"http:", "https:", "mailto:", "tel:"} {
		if strings.HasPrefix(p, prefix) {
			return s
		}
	}
	if hasScheme(p) || strings.HasPrefix(p, "//") || strings.HasPrefix(p, "\\") {
		return "#"
	}
	return s
}
func SafeSrc(raw string, ctx RenderContext) *string {
	s := trim(raw)
	if s == "" {
		return nil
	}
	if strings.HasPrefix(s, designhall.DesignURIPrefix) {
		if v, ok := ctx.Assets[s]; ok {
			return &v
		}
		return nil
	}
	p := probe(s)
	if strings.HasPrefix(p, "https:") {
		return &s
	}
	if strings.HasPrefix(p, "data:") {
		if designhall.IsDataImage(s) {
			return &s
		}
		return nil
	}
	if hasScheme(p) || strings.HasPrefix(p, "//") || strings.HasPrefix(p, "\\") {
		return nil
	}
	return &s
}
func SafeVideo(raw string) *string {
	s := trim(raw)
	if s == "" {
		return nil
	}
	p := probe(s)
	if strings.HasPrefix(p, "https:") {
		return &s
	}
	if hasScheme(p) || strings.HasPrefix(p, "//") || strings.HasPrefix(p, "\\") {
		return nil
	}
	return &s
}
func Text(p Props, key string) string {
	v, _ := p.Get(key)
	switch x := v.(type) {
	case string:
		return x
	case json.Number:
		return string(x)
	case float64:
		return string(serdejson.MarshalFloat64(x))
	}
	return ""
}
func flag(p Props, key string, def bool) bool {
	v, _ := p.Get(key)
	if b, ok := v.(bool); ok {
		return b
	}
	return def
}
func Lines(p Props, key string) []string {
	v, _ := p.Get(key)
	out := []string{}
	switch x := v.(type) {
	case []any:
		for _, v := range x {
			if s, ok := v.(string); ok && trim(s) != "" {
				out = append(out, s)
			}
		}
	case string:
		for _, s := range strings.Split(x, "\n") {
			s = trim(s)
			if s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

type Link struct{ Label, Href string }

func Links(p Props, key string) []Link {
	v, _ := p.Get(key)
	a, ok := v.([]any)
	out := []Link{}
	if !ok {
		return out
	}
	for _, v := range a {
		label, ok := get(v, "label").(string)
		if !ok {
			continue
		}
		href := "#"
		if s, ok := get(v, "href").(string); ok {
			href = s
		}
		out = append(out, Link{label, href})
	}
	return out
}
func Initials(name string) string {
	out := ""
	for i, s := range strings.Fields(name) {
		if i == 2 {
			break
		}
		for _, r := range s {
			out += string(r)
			break
		}
	}
	return cases.Upper(language.Und).String(out)
}
func iconPath(name string) string {
	for _, i := range icons {
		if i.Name == name {
			return i.Path
		}
	}
	return ""
}
func svg(path, cls string) string {
	return `<svg class="` + cls + `" viewBox="0 0 24 24" aria-hidden="true"><path d="` + path + `"/></svg>`
}
func icon(name string) string {
	key := trim(name)
	if key == "" {
		return ""
	}
	if p := iconPath(key); p != "" {
		return `<span class="os-icon" aria-hidden="true">` + svg(p, "os-ico") + `</span>`
	}
	r := []rune(key)
	if len(r) > 3 {
		r = r[:3]
	}
	return `<span class="os-icon os-icon--text" aria-hidden="true">` + Esc(string(r)) + `</span>`
}
func textEl(tag, cls string, p Props, key string, multi bool) string {
	v := Text(p, key)
	if trim(v) == "" {
		return ""
	}
	body := Esc(v)
	if multi {
		body = EscLines(v)
	}
	return `<` + tag + ` class="` + cls + `">` + body + `</` + tag + `>`
}
func button(ctx RenderContext, p Props, labelKey, hrefKey, kind, extra string) string {
	label := Text(p, labelKey)
	if trim(label) == "" {
		return ""
	}
	arrow := ""
	if kind == "ghost" {
		arrow = svg(arrowPath, "os-ico os-ico--arrow")
	}
	cls := "os-btn os-btn--" + kind
	if extra != "" {
		cls += " " + extra
	}
	return `<a class="` + cls + `" href="` + Esc(SafeHref(Text(p, hrefKey), ctx)) + `"><span>` + Esc(label) + `</span>` + arrow + `</a>`
}
func actions(ctx RenderContext, p Props) string {
	a, b := button(ctx, p, "primary_label", "primary_href", "primary", ""), button(ctx, p, "secondary_label", "secondary_href", "ghost", "")
	if a == "" && b == "" {
		return ""
	}
	return `<div class="os-actions">` + a + b + `</div>`
}
func head(p Props) string {
	k, t, s := textEl("p", "os-kicker", p, "eyebrow", false), textEl("h2", "os-h2", p, "heading", true), textEl("p", "os-sub", p, "subheading", true)
	if k == "" && t == "" && s == "" {
		return ""
	}
	return `<header class="os-head">` + k + t + s + `</header>`
}
func items(s Section, block string) []Block {
	out := []Block{}
	for _, b := range s.Blocks {
		if b.Block == block {
			out = append(out, b)
		}
	}
	return out
}
func iStyle(i int) string { return ` style="--os-i: ` + strconv.Itoa(i) + `"` }
func logo(ctx RenderContext, p Props) string {
	return `<a class="os-logo" href="` + Esc(ctx.HomeHref) + `"><span class="os-logo__mark" aria-hidden="true"></span><span>` + Esc(Text(p, "logo")) + `</span></a>`
}
func checks(list []string, cls string) string {
	if len(list) == 0 {
		return ""
	}
	body := ""
	for _, x := range list {
		body += `<li>` + svg(iconPath("check"), "os-ico") + `<span>` + Esc(x) + `</span></li>`
	}
	return `<ul class="` + cls + `">` + body + `</ul>`
}
func price(p Props) string {
	period := Text(p, "period")
	per := ""
	if period != "" {
		per = `<span class="os-price__p">` + Esc(period) + `</span>`
	}
	return `<p class="os-price"><span class="os-price__v">` + Esc(Text(p, "price")) + `</span>` + per + `</p>`
}
func embed3D(ctx RenderContext, b Block) string {
	src := Text(b.Props, "src")
	info, present := ctx.Embeds[trim(src)]
	present = present && src != ""
	title := ""
	if present {
		title = info.Title
	}
	if title == "" {
		title = Text(b.Props, "label")
	}
	if title == "" {
		title = "Your product in 3D"
	}
	alt := Text(b.Props, "alt")
	if alt == "" {
		alt = title
	}
	cls := "os-embed os-embed-3d"
	if flag(b.Props, "auto_rotate", true) {
		cls += " os-embed--spin"
	}
	if flag(b.Props, "tilt_on_hover", true) {
		cls += " os-embed--tilt"
	}
	stage := ""
	if present && info.Poster != nil {
		stage = `<img class="os-embed-3d__poster" src="` + Esc(*info.Poster) + `" alt="` + Esc(alt) + `" loading="lazy">`
	} else {
		stage = `<div class="os-embed-3d__art" role="img" aria-label="` + Esc(alt) + `"><span class="os-orb"></span><span class="os-ring"></span><span class="os-card3d"><span class="os-card3d__chip"></span><span class="os-card3d__name">` + Esc(title) + `</span></span></div>`
	}
	return `<figure class="` + cls + `"><div class="os-embed-3d__stage">` + stage + `</div>` + textEl("figcaption", "os-caption", b.Props, "caption", false) + `</figure>`
}
func imageFigure(ctx RenderContext, b Block, cls string, i *int) string {
	alt := Text(b.Props, "alt")
	img := ""
	if src := SafeSrc(Text(b.Props, "src"), ctx); src != nil {
		img = `<img class="os-img" src="` + Esc(*src) + `" alt="` + Esc(alt) + `" loading="lazy">`
	} else {
		if alt == "" {
			alt = "Image placeholder"
		}
		img = `<div class="os-img os-img--empty" role="img" aria-label="` + Esc(alt) + `"></div>`
	}
	style := ""
	if i != nil {
		style = iStyle(*i)
	}
	return `<figure class="` + cls + `"` + style + `>` + img + textEl("figcaption", "os-caption", b.Props, "caption", false) + `</figure>`
}
func media(ctx RenderContext, s Section) string {
	allowed := MediaSlot(s.Block)
	for _, b := range s.Blocks {
		for _, a := range allowed {
			if b.Block == a {
				if a == "embed/3d" {
					return embed3D(ctx, b)
				}
				return imageFigure(ctx, b, "os-embed os-embed-img", nil)
			}
		}
	}
	return ""
}
func featureVisual(ctx RenderContext, b Block) string {
	if src := SafeSrc(Text(b.Props, "image"), ctx); src != nil {
		return `<img class="os-img" src="` + Esc(*src) + `" alt="` + Esc(Text(b.Props, "title")) + `" loading="lazy">`
	}
	path := iconPath(trim(Text(b.Props, "icon")))
	if path == "" {
		path = iconPath("sparkle")
	}
	return `<div class="os-img os-img--empty os-img--icon" aria-hidden="true">` + svg(path, "os-ico") + `</div>`
}

const deco = `<div class="os-deco" aria-hidden="true"><span class="os-deco__a"></span><span class="os-deco__b"></span></div>`

func feature(b Block, i int) string {
	return `<article class="os-card os-feature os-item"` + iStyle(i) + `>` + icon(Text(b.Props, "icon")) + textEl("h3", "os-h3", b.Props, "title", false) + textEl("p", "os-text", b.Props, "body", true) + `</article>`
}
func tier(ctx RenderContext, b Block, i int) string {
	p := b.Props
	cls, kind := "", "ghost"
	if flag(p, "highlight", false) {
		cls, kind = " os-tier--hl", "primary"
	}
	return `<article class="os-card os-tier os-item` + cls + `"` + iStyle(i) + `>` + textEl("span", "os-badge", p, "badge", false) + textEl("h3", "os-tier__name", p, "name", false) + price(p) + textEl("p", "os-text", p, "blurb", true) + checks(Lines(p, "features"), "os-checks") + button(ctx, p, "cta_label", "cta_href", kind, "os-btn--block") + `</article>`
}
func person(p Props) string {
	name := Text(p, "name")
	if trim(name) == "" && trim(Text(p, "role")) == "" {
		return ""
	}
	return `<figcaption class="os-person"><span class="os-avatar" aria-hidden="true">` + Esc(Initials(name)) + `</span><span class="os-person__who">` + textEl("strong", "os-person__name", p, "name", false) + textEl("span", "os-person__role", p, "role", false) + `</span></figcaption>`
}
func SplitParagraphs(raw string) []string {
	out := []string{}
	cur := ""
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if trim(line) == "" {
			if trim(cur) != "" {
				out = append(out, trim(cur))
			}
			cur = ""
		} else {
			if cur != "" {
				cur += "\n"
			}
			cur += line
		}
	}
	if trim(cur) != "" {
		out = append(out, trim(cur))
	}
	return out
}
func SectionClasses(s Section, theme Theme) ([]string, *string) {
	family, variant, _ := strings.Cut(s.Block, "/")
	or := func(v, d string) string {
		if v == "" {
			return d
		}
		return v
	}
	bg := theme.Background(s.Style.Background)
	classes := []string{"os-sec", "os-" + family, "os-" + family + "--" + variant, "os-tone-" + bg.Tone, "os-space-" + or(s.Style.Spacing, "m"), "os-align-" + or(s.Style.Align, "left")}
	if s.Style.Motion != "" && s.Style.Motion != "none" {
		classes = append(classes, "os-motion-"+s.Style.Motion)
	}
	if bg.Preset != nil {
		classes = append(classes, "os-bg-"+*bg.Preset)
	}
	switch s.Style.MinHeight {
	case "80vh":
		classes = append(classes, "os-minh-80")
	case "100vh":
		classes = append(classes, "os-minh-100")
	}
	for _, bp := range s.Responsive.Hide {
		classes = append(classes, "os-hide-"+bp)
	}
	if s.Responsive.Stack == "media-first" {
		classes = append(classes, "os-stack-first")
	}
	if s.Responsive.MobileAlign != "" {
		classes = append(classes, "os-malign-"+s.Responsive.MobileAlign)
	}
	return classes, bg.CSS
}
func RenderSection(s Section, ctx RenderContext) string {
	if s.Hidden {
		return ""
	}
	known := false
	for _, b := range SectionBlocks {
		known = known || s.Block == b
	}
	if !known {
		return ""
	}
	classes, bg := SectionClasses(s, ctx.Theme)
	style := ""
	if bg != nil {
		style = ` style="--os-bg: ` + Esc(*bg) + `"`
	}
	tag := "section"
	if strings.HasPrefix(s.Block, "nav/") {
		tag = "header"
	} else if strings.HasPrefix(s.Block, "footer/") {
		tag = "footer"
	}
	return `<` + tag + ` id="` + Esc(s.ID) + `" class="` + Esc(strings.Join(classes, " ")) + `"` + style + `>` + sectionBody(ctx, s) + `</` + tag + `>`
}
func RenderPageBody(p Page, ctx RenderContext) string {
	parts := make([]string, len(p.Sections))
	for i, s := range p.Sections {
		parts[i] = RenderSection(s, ctx)
	}
	return strings.Join(parts, "\n")
}
func PageFileName(doc SiteDoc, idx int) string {
	if idx > 0 && idx < len(doc.Pages) {
		p := doc.Pages[idx]
		if p.Slug != "" {
			return p.Slug + ".html"
		}
		return p.ID + ".html"
	}
	return "index.html"
}
func PageTitle(doc SiteDoc, idx int) string {
	site, page := trim(doc.Title), ""
	if idx >= 0 && idx < len(doc.Pages) {
		page = trim(doc.Pages[idx].Title)
	}
	if idx == 0 || page == "" {
		if site != "" {
			return site
		}
		if page != "" {
			return page
		}
		return "Site"
	}
	if site == "" {
		return page
	}
	return page + " · " + site
}
func RenderDocument(doc SiteDoc, idx int, ctx RenderContext, css CSS) string {
	if idx < 0 || idx >= len(doc.Pages) {
		return ""
	}
	p := doc.Pages[idx]
	lang := trim(doc.Settings.Lang)
	if lang == "" {
		lang = "en"
	}
	r := []rune(lang)
	if len(r) > 16 {
		r = r[:16]
	}
	lang = string(r)
	desc := trim(p.Description)
	if desc == "" {
		desc = trim(doc.Settings.Description)
	}
	if desc != "" {
		desc = `<meta name="description" content="` + Esc(desc) + `">` + "\n"
	}
	style := `<link rel="stylesheet" href="` + Esc(css.link) + `">` + "\n"
	if css.inline != nil {
		style = "<style>\n" + *css.inline + "</style>\n"
	}
	return "<!doctype html>\n<html lang=\"" + Esc(lang) + "\">\n<head>\n<meta charset=\"utf-8\">\n<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n<title>" + Esc(PageTitle(doc, idx)) + "</title>\n" + desc + "<meta name=\"generator\" content=\"Otto Site Studio\">\n" + style + "</head>\n<body>\n<div class=\"os-site\">\n" + RenderPageBody(p, ctx) + "\n</div>\n</body>\n</html>\n"
}
