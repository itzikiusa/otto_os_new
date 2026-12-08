package site

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"math"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"strconv"
	"strings"
)

// SharedStylesheet is the actual Site Studio stylesheet embedded into both
// standalone archives and self-contained previews.
//
//go:embed assets/site.css
var SharedStylesheet string

type PinnedRef struct {
	Role         string  `json:"role"`
	URI          string  `json:"uri"`
	ArtifactID   string  `json:"artifact_id"`
	VersionID    *string `json:"version_id"`
	Seq          *int64  `json:"seq"`
	Title        string  `json:"title"`
	Policy       string  `json:"policy"`
	Missing      bool    `json:"missing"`
	PosterPinned bool    `json:"poster_pinned"`
	PosterBlob   *string `json:"poster_blob"`
}
type File struct {
	Name  string
	Bytes []byte
}
type Resolved struct {
	Theme    Theme
	Embeds   map[string]EmbedInfo
	Assets   map[string]string
	Files    []File
	Pinned   []PinnedRef
	Warnings []string
}

func PinnedRole(set []PinnedRef, role string) *PinnedRef {
	for i := range set {
		if set[i].Role == role {
			return &set[i]
		}
	}
	return nil
}
func PinnedVersion(set []PinnedRef, uri string) *string {
	for _, r := range set {
		if r.Role != "site" && r.Role != "brand" && r.URI == uri {
			if r.VersionID == nil {
				return nil
			}
			v := *r.VersionID
			return &v
		}
	}
	return nil
}
func SiteCSS(theme Theme) string {
	return "/* Otto Site Studio: brand tokens first (--brand-<group>-<name>), then the site stylesheet. */\n" + theme.CSS() + theme.DocumentCSS() + SharedStylesheet
}
func renderCtx(r Resolved, pages map[string]string, home string) RenderContext {
	return RenderContext{Theme: r.Theme, Embeds: r.Embeds, Assets: r.Assets, Pages: pages, HomeHref: home}
}
func StaticFiles(doc SiteDoc, r Resolved, cap uint64) ([]File, error) {
	pages := map[string]string{}
	for i, p := range doc.Pages {
		pages[p.ID] = PageFileName(doc, i)
	}
	ctx := renderCtx(r, pages, "index.html")
	out := []File{}
	exists := func(name string) bool {
		for _, f := range out {
			if f.Name == name {
				return true
			}
		}
		return false
	}
	for i := range doc.Pages {
		name := PageFileName(doc, i)
		if exists(name) {
			return nil, core.Error{Kind: core.Invalid, Detail: "duplicate site output " + name}
		}
		out = append(out, File{name, []byte(RenderDocument(doc, i, ctx, LinkCSS("site.css")))})
		if e := CheckArchiveBudget(out, cap); e != nil {
			return nil, e
		}
	}
	out = append(out, File{"site.css", []byte(SiteCSS(r.Theme))})
	for _, f := range r.Files {
		if !exists(f.Name) {
			out = append(out, f)
			if e := CheckArchiveBudget(out, cap); e != nil {
				return nil, e
			}
		}
	}
	pinned := r.Pinned
	if pinned == nil {
		pinned = []PinnedRef{}
	}
	raw, _ := orderedjson.Marshal(pinned)
	var manifest bytes.Buffer
	_ = json.Indent(&manifest, raw, "", "  ")
	data := manifest.Bytes()
	out = append(out, File{"otto-publish.json", data})
	if e := CheckArchiveBudget(out, cap); e != nil {
		return nil, e
	}
	return out, nil
}
func CheckArchiveBudget(files []File, cap uint64) error {
	n := uint64(22)
	for _, f := range files {
		for _, v := range []uint64{uint64(len(f.Bytes)), 76, uint64(len(f.Name)), uint64(len(f.Name))} {
			if v > math.MaxUint64-n {
				return core.Error{Kind: core.PayloadTooLarge, Detail: "site archive exceeds the export byte budget"}
			}
			n += v
		}
	}
	if n > cap {
		return core.Error{Kind: core.PayloadTooLarge, Detail: "site archive exceeds the export byte budget"}
	}
	return nil
}
func PreviewSegment(doc SiteDoc, idx int) *string {
	if idx <= 0 || idx >= len(doc.Pages) {
		return nil
	}
	p := doc.Pages[idx]
	v := p.Slug
	if v == "" {
		v = p.ID
	}
	return &v
}
func PageIndex(doc SiteDoc, segment *string) *int {
	s := ""
	if segment != nil {
		s = strings.TrimSpace(*segment)
	}
	if s == "" {
		if len(doc.Pages) == 0 {
			return nil
		}
		i := 0
		return &i
	}
	for i, p := range doc.Pages {
		if p.Slug != "" && p.Slug == s || p.ID == s {
			return &i
		}
	}
	return nil
}
func PreviewHTML(doc SiteDoc, idx int, r Resolved, base, query string) string {
	pages := map[string]string{}
	for i, p := range doc.Pages {
		url := base
		if seg := PreviewSegment(doc, i); seg != nil {
			url += "/" + *seg
		}
		pages[p.ID] = url + query
	}
	return RenderDocument(doc, idx, renderCtx(r, pages, base+query), InlineCSS(SiteCSS(r.Theme)))
}
func ZIPName(title string, seq int64) string {
	slug := "site"
	for _, c := range title {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
			slug = brandSlug(title)
			break
		}
	}
	return slug + "-v" + strconv.FormatInt(seq, 10) + ".zip"
}
func brandSlug(s string) string {
	out := []byte{}
	for _, c := range s {
		switch {
		case c >= 'A' && c <= 'Z':
			out = append(out, byte(c+32))
		case c >= 'a' && c <= 'z' || c >= '0' && c <= '9':
			out = append(out, byte(c))
		case len(out) > 0 && out[len(out)-1] != '-':
			out = append(out, '-')
		}
		if len(out) >= 60 {
			break
		}
	}
	v := strings.Trim(string(out), "-")
	if v == "" {
		return "brand"
	}
	return v
}
