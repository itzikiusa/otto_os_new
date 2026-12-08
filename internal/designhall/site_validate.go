package designhall

import (
	"fmt"
	"otto/internal/orderedjson"
	"strings"
)

var siteSections = []string{"nav/bar", "hero/split", "hero/centered", "hero/fullbleed", "hero/stacked", "features/grid", "features/alternating", "features/bento", "features/steps", "features/stats", "social/logos", "social/testimonials", "social/quote", "pricing/tiers", "pricing/compare", "pricing/single", "faq/accordion", "faq/grid", "cta/band", "cta/split", "cta/card", "content/text", "media/3d-embed", "media/video", "media/gallery", "footer/columns", "footer/simple"}
var siteItems = []string{"item/link", "item/feature", "item/step", "item/stat", "item/logo", "item/testimonial", "item/tier", "item/faq", "item/column", "embed/3d", "embed/image"}
var siteAligns = []string{"left", "center"}

func ValidSiteID(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for i := range s {
		if !uriIDChar(s[i]) {
			return false
		}
	}
	return true
}
func ValidSiteSlug(s string) bool {
	if s == "" || len(s) > 64 || s[0] == '-' || s[len(s)-1] == '-' || strings.Contains(s, "--") {
		return false
	}
	for i := range s {
		b := s[i]
		if !(b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '-') {
			return false
		}
	}
	return true
}
func siteScheme(v string) string {
	probe := asciiLower(strings.Map(func(r rune) rune {
		if r <= 0x20 {
			return -1
		}
		return r
	}, v))
	if strings.HasPrefix(probe, "//") || strings.HasPrefix(probe, "\\") {
		return "//"
	}
	if probe == "" || probe[0] < 'a' || probe[0] > 'z' {
		return ""
	}
	for i := 1; i < len(probe); i++ {
		b := probe[i]
		if b == ':' {
			return probe[:i]
		}
		if !uriAlnum(b) && b != '+' && b != '.' && b != '-' {
			return ""
		}
	}
	return ""
}
func IsDataImage(s string) bool {
	lower := asciiLower(s)
	rest, ok := strings.CutPrefix(lower, "data:image/")
	if !ok {
		return false
	}
	for _, typ := range []string{"png", "jpeg", "gif", "webp"} {
		if payload, ok := strings.CutPrefix(rest, typ+";base64,"); ok {
			if payload == "" {
				return false
			}
			for i := range payload {
				b := payload[i]
				if !uriAlnum(b) && b != '+' && b != '/' && b != '=' {
					return false
				}
			}
			return true
		}
	}
	return false
}
func siteURLProblem(kind, s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if kind == "href" {
		if id, ok := strings.CutPrefix(s, "page:"); ok {
			if ValidSiteID(id) {
				return ""
			}
			return "page links look like page:<page id>"
		}
	}
	if strings.HasPrefix(s, "otto://") {
		if ParseDesignURI(s) != nil {
			return ""
		}
		return "not a valid otto://design/<id>[@approved|@latest|@vN] reference"
	}
	sc := siteScheme(s)
	if sc == "" {
		return ""
	}
	if kind == "href" && inStrings(sc, []string{"http", "https", "mailto", "tel"}) || kind == "src" && (sc == "https" || sc == "data" && IsDataImage(s)) || kind == "video" && sc == "https" {
		return ""
	}
	if sc == "//" {
		return "the protocol-relative scheme is not allowed"
	}
	return "the " + sc + ": scheme is not allowed"
}
func siteURLKind(key string) string {
	if key == "href" || strings.HasSuffix(key, "_href") || key == "form_action" {
		return "href"
	}
	if key == "image" || key == "poster" {
		return "src"
	}
	return ""
}

type siteAccumulator struct{ out []string }

func (a *siteAccumulator) add(path, msg string) {
	if len(a.out) >= 20 {
		return
	}
	if path != "" {
		msg = path + ": " + msg
	}
	a.out = append(a.out, msg)
}
func joinPath(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}
func (a *siteAccumulator) checkString(o *orderedjson.Object, key string, max int, path string) {
	if v, ok := o.Get(key); ok {
		if s, ok := v.(string); !ok || chars(s) > max {
			a.add(joinPath(path, key), fmt.Sprintf("must be a string of at most %d characters", max))
		}
	}
}
func (a *siteAccumulator) checkEnum(o *orderedjson.Object, key string, allowed []string, path string) {
	if v, ok := o.Get(key); ok {
		if s, ok := v.(string); !ok || s != "" && !inStrings(s, allowed) {
			a.add(joinPath(path, key), "must be one of "+strings.Join(allowed, ", "))
		}
	}
}
func (a *siteAccumulator) checkID(v any, path string, seen map[string]bool) {
	if id, ok := v.(string); ok && ValidSiteID(id) {
		if seen[id] {
			a.add(path, "duplicate id \""+id+"\" (section and block ids are unique per document)")
		}
		seen[id] = true
	} else {
		a.add(path, "must be 1–64 letters, digits, _ or -")
	}
}
func (a *siteAccumulator) checkURI(o *orderedjson.Object, key, path, what string) {
	if v, ok := o.Get(key); ok {
		if s, ok := v.(string); !ok || s != "" && ParseDesignURI(s) == nil {
			a.add(path, what)
		}
	}
}
func (a *siteAccumulator) checkProps(parent *orderedjson.Object, path string, media bool) {
	props, ok := parent.Get("props")
	if !ok {
		return
	}
	m := obj(props)
	if m == nil {
		a.add(path, "must be an object")
		return
	}
	m.Range(func(k string, v any) bool {
		p := path + "." + k
		switch x := v.(type) {
		case string:
			if chars(x) > 20000 {
				a.add(p, "at most 20000 characters")
			}
			kind := siteURLKind(k)
			if k == "src" {
				kind = "video"
				if media {
					kind = "src"
				}
			}
			if kind != "" {
				if why := siteURLProblem(kind, x); why != "" {
					a.add(p, why)
				}
			}
		case []any:
			if len(x) > 100 {
				a.add(p, "at most 100 entries")
			}
			for i, item := range x {
				ip := fmt.Sprintf("%s[%d]", p, i)
				if s, ok := item.(string); ok {
					if chars(s) > 2000 {
						a.add(ip, "at most 2000 characters")
					}
					continue
				}
				o := obj(item)
				if o != nil {
					_, label := get(o, "label").(string)
					h, hp := o.Get("href")
					_, hs := h.(string)
					if label && (!hp || hs) {
						if href, ok := h.(string); ok {
							if why := siteURLProblem("href", href); why != "" {
								a.add(ip+".href", why)
							}
						}
						continue
					}
				}
				a.add(ip, "list entries are strings or {label, href} links")
			}
		case *orderedjson.Object:
			a.add(p, "props are strings, numbers, booleans or lists")
		}
		return true
	})
}
func (a *siteAccumulator) checkStyle(parent *orderedjson.Object, path string) {
	v, ok := parent.Get("style")
	if !ok {
		return
	}
	o := obj(v)
	if o == nil {
		a.add(path, "must be an object")
		return
	}
	if v, ok := o.Get("background"); ok {
		valid := false
		if bg, ok := v.(string); ok {
			valid = bg == ""
			if strings.HasPrefix(bg, "#") {
				h := bg[1:]
				valid = (len(h) == 3 || len(h) == 6 || len(h) == 8) && NormalizeHex(bg) != nil && strings.TrimSpace(bg) == bg
			}
			if n, ok := strings.CutPrefix(bg, "token:color."); ok {
				valid = ValidTokenName(n)
			}
			if g, ok := strings.CutPrefix(bg, "gradient:"); ok {
				valid = inStrings(g, []string{"soft", "primary", "ink", "sunset"})
			}
		}
		if !valid {
			a.add(path+".background", "must be token:color.<name>, gradient:<soft|primary|ink|sunset> or #hex")
		}
	}
	a.checkEnum(o, "spacing", []string{"s", "m", "l", "xl"}, path)
	a.checkEnum(o, "align", siteAligns, path)
	a.checkEnum(o, "motion", []string{"none", "fade-up", "scroll-reveal", "parallax", "tilt-hover"}, path)
	a.checkEnum(o, "min_height", []string{"auto", "80vh", "100vh"}, path)
}
func (a *siteAccumulator) checkResponsive(parent *orderedjson.Object, path string) {
	v, ok := parent.Get("responsive")
	if !ok {
		return
	}
	o := obj(v)
	if o == nil {
		a.add(path, "must be an object")
		return
	}
	if h, ok := o.Get("hide"); ok {
		items, ok := h.([]any)
		valid := ok
		for _, x := range items {
			if s, ok := x.(string); !ok || !inStrings(s, []string{"desktop", "tablet", "mobile"}) {
				valid = false
			}
		}
		if !valid {
			a.add(path+".hide", "must be a list of desktop, tablet, mobile")
		}
	}
	a.checkEnum(o, "stack", []string{"media-first", "media-last"}, path)
	a.checkEnum(o, "mobile_align", siteAligns, path)
}
func ValidateSite(v any) error {
	issues := SiteIssues(v)
	if len(issues) > 0 {
		return invalidContent("otto-site: " + strings.Join(issues, "; "))
	}
	return nil
}
func SiteIssues(v any) []string {
	a := siteAccumulator{out: []string{}}
	root := obj(v)
	if root == nil {
		a.add("", "the document must be a JSON object")
		return a.out
	}
	if textValue(get(root, "type")) != "otto-site" {
		a.add("type", "must be \"otto-site\"")
	}
	if ver, ok := root.Get("version"); ok {
		n, ok := unsigned(ver)
		if !ok || n != 1 {
			a.add("version", "must be 1")
		}
	}
	a.checkString(root, "title", 300, "")
	a.checkURI(root, "brand", "brand", "must be an otto://design/<brand kit id>[@approved|@latest|@vN] reference")
	if settings, ok := root.Get("settings"); ok {
		if o := obj(settings); o != nil {
			for _, k := range []string{"domain", "lang", "description"} {
				a.checkString(o, k, 1000, "settings")
			}
		} else {
			a.add("settings", "must be an object")
		}
	}
	pv, ok := root.Get("pages")
	if !ok {
		return a.out
	}
	pages, ok := pv.([]any)
	if !ok {
		a.add("pages", "must be an array")
		return a.out
	}
	if len(pages) > 50 {
		a.add("pages", "at most 50 pages")
	}
	routes := map[string]int{"index": 0}
	for pi, page := range pages {
		for _, k := range []string{"id", "slug"} {
			if route, ok := get(page, k).(string); ok && route != "" {
				if previous, ok := routes[route]; ok && previous != pi {
					a.add(fmt.Sprintf("pages[%d]", pi), fmt.Sprintf("page route \"%s\" conflicts with pages[%d]", route, previous))
				}
				routes[route] = pi
			}
		}
	}
	pageIDs, slugs, nodeIDs := map[string]bool{}, map[string]bool{}, map[string]bool{}
	nodes := 0
	for pi, page := range pages {
		pp := fmt.Sprintf("pages[%d]", pi)
		o := obj(page)
		if o == nil {
			a.add(pp, "must be an object")
			continue
		}
		id, ok := get(o, "id").(string)
		if ok && ValidSiteID(id) {
			if pageIDs[id] {
				a.add(pp+".id", "duplicate page id \""+id+"\"")
			}
			pageIDs[id] = true
		} else {
			a.add(pp+".id", "must be 1–64 letters, digits, _ or -")
		}
		a.checkString(o, "title", 200, pp)
		a.checkString(o, "description", 1000, pp)
		if v, ok := o.Get("slug"); ok {
			if s, ok := v.(string); ok && s == "" {
			} else if ok && ValidSiteSlug(s) {
				if s == "index" {
					a.add(pp+".slug", "\"index\" is reserved for the home page")
				} else {
					if slugs[s] {
						a.add(pp+".slug", "duplicate slug \""+s+"\"")
					}
					slugs[s] = true
				}
			} else {
				a.add(pp+".slug", "must be empty (home) or lowercase words joined by -")
			}
		}
		sv, ok := o.Get("sections")
		if !ok {
			continue
		}
		sections, ok := sv.([]any)
		if !ok {
			a.add(pp+".sections", "must be an array")
			continue
		}
		if len(sections) > 200 {
			a.add(pp+".sections", "at most 200 sections per page")
		}
		for si, sec := range sections {
			sp := fmt.Sprintf("%s.sections[%d]", pp, si)
			o := obj(sec)
			if o == nil {
				a.add(sp, "must be an object")
				continue
			}
			nodes++
			a.checkID(get(o, "id"), sp+".id", nodeIDs)
			a.checkBlock(o, sp, siteSections, true)
			a.checkString(o, "name", 120, sp)
			if h, ok := o.Get("hidden"); ok {
				if _, ok := h.(bool); !ok {
					a.add(sp+".hidden", "must be true or false")
				}
			}
			a.checkURI(o, "derived_from", sp+".derived_from", "must be an otto://design/<site>@v<n>#<section> reference")
			a.checkProps(o, sp+".props", false)
			a.checkStyle(o, sp+".style")
			a.checkResponsive(o, sp+".responsive")
			bv, ok := o.Get("blocks")
			if !ok {
				continue
			}
			blocks, ok := bv.([]any)
			if !ok {
				a.add(sp+".blocks", "must be an array")
				continue
			}
			if len(blocks) > 100 {
				a.add(sp+".blocks", "at most 100 blocks per section")
			}
			for bi, b := range blocks {
				bp := fmt.Sprintf("%s.blocks[%d]", sp, bi)
				o := obj(b)
				if o == nil {
					a.add(bp, "must be an object")
					continue
				}
				nodes++
				a.checkID(get(o, "id"), bp+".id", nodeIDs)
				a.checkBlock(o, bp, siteItems, false)
				kind := textValue(get(o, "block"))
				a.checkProps(o, bp+".props", kind == "embed/3d" || kind == "embed/image")
			}
		}
	}
	if nodes > 5000 {
		a.add("pages", "at most 5000 sections and blocks in total")
	}
	return a.out
}
func (a *siteAccumulator) checkBlock(o *orderedjson.Object, path string, allowed []string, section bool) {
	if v, ok := o.Get("block"); ok {
		s, ok := v.(string)
		if ok && inStrings(s, allowed) {
			return
		}
		what := "(none)"
		if ok {
			what = "\"" + s + "\""
		}
		label := "unknown block "
		if section {
			label = "unknown section block "
		}
		a.add(path+".block", label+what+" (known: "+strings.Join(allowed, ", ")+")")
	}
}
