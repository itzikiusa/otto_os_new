package proof

import (
	"fmt"
	"strings"
)

type ReportView struct {
	Pack        Pack
	Artifacts   []Artifact
	Contract    DoneContract
	Badges      []string
	GeneratedAt string
}

func reportTitle(p Pack) string {
	if p.Title == "" {
		return p.WorkItemID
	}
	return p.Title
}
func artifactPreview(a Artifact) string {
	if a.ContentRef == nil {
		return ""
	}
	p, _ := Preview(*a.ContentRef)
	return p
}
func RenderReportMD(v ReportView) string {
	p := v.Pack
	var s strings.Builder
	fmt.Fprintf(&s, "# Proof Pack — %s\n\n", reportTitle(p))
	fmt.Fprintf(&s, "- **Status:** %s\n- **Done contract:** %d/100\n- **Risk:** %d/100\n- **Work item:** %s `%s`\n- **Generated:** %s\n\n", p.Status, v.Contract.Score, p.RiskScore, p.WorkItemKind, p.WorkItemID, v.GeneratedAt)
	if len(v.Badges) > 0 {
		fmt.Fprintf(&s, "**Badges:** %s\n\n", strings.Join(v.Badges, ", "))
	}
	if p.Summary != "" {
		fmt.Fprintf(&s, "%s\n\n", p.Summary)
	}
	if p.WaivedBy != nil && p.WaivedReason != nil {
		at := ""
		if p.WaivedAt != nil {
			at = " at " + *p.WaivedAt
		}
		fmt.Fprintf(&s, "> ⚠️ **Waived** by `%s`%s: %s\n\n", *p.WaivedBy, at, *p.WaivedReason)
	}
	s.WriteString("## Done contract\n\n")
	for _, i := range v.Contract.Items {
		mark, req := " ", ""
		if i.Satisfied {
			mark = "x"
		}
		if i.Required {
			req = " *(required)*"
		}
		fmt.Fprintf(&s, "- [%s] %s%s — %s\n", mark, i.Label, req, i.Detail)
	}
	s.WriteByte('\n')
	s.WriteString("## Evidence\n\n")
	for _, a := range v.Artifacts {
		fmt.Fprintf(&s, "### %s · %s · `%s`\n\n", a.Kind, a.Title, a.Status)
		if a.ContentSHA256 != nil {
			fmt.Fprintf(&s, "`sha256:%s`\n\n", *a.ContentSHA256)
		}
		pv := artifactPreview(a)
		if pv != "" && !a.Kind.IsMedia() {
			s.WriteString("```\n")
			s.WriteString(pv)
			s.WriteString("\n```\n\n")
		} else if a.Kind.IsMedia() {
			ref := ""
			if a.ContentRef != nil {
				ref = *a.ContentRef
			}
			fmt.Fprintf(&s, "_(media: %s)_\n\n", ref)
		}
	}
	return s.String()
}
func escHTML(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;").Replace(s)
}
func RenderReportHTML(v ReportView) string {
	p := v.Pack
	var body strings.Builder
	fmt.Fprintf(&body, "<h1>Proof Pack — %s</h1>", escHTML(reportTitle(p)))
	fmt.Fprintf(&body, "<p class=meta><b>Status:</b> %s &middot; <b>Done contract:</b> %d/100 &middot; <b>Risk:</b> %d/100 &middot; <b>%s</b> <code>%s</code> &middot; %s</p>", escHTML(string(p.Status)), v.Contract.Score, p.RiskScore, escHTML(string(p.WorkItemKind)), escHTML(p.WorkItemID), escHTML(v.GeneratedAt))
	if len(v.Badges) > 0 {
		body.WriteString("<p>")
		for _, b := range v.Badges {
			fmt.Fprintf(&body, "<span class=badge>%s</span> ", escHTML(b))
		}
		body.WriteString("</p>")
	}
	if p.Summary != "" {
		fmt.Fprintf(&body, "<p>%s</p>", escHTML(p.Summary))
	}
	if p.WaivedBy != nil && p.WaivedReason != nil {
		at := ""
		if p.WaivedAt != nil {
			at = " at " + escHTML(*p.WaivedAt)
		}
		fmt.Fprintf(&body, "<p class=waived>⚠️ Waived by <code>%s</code>%s: %s</p>", escHTML(*p.WaivedBy), at, escHTML(*p.WaivedReason))
	}
	body.WriteString("<h2>Done contract</h2><ul class=contract>")
	for _, i := range v.Contract.Items {
		class, mark, req := "miss", "✗", ""
		if i.Satisfied {
			class, mark = "ok", "✓"
		}
		if i.Required {
			req = " (required)"
		}
		fmt.Fprintf(&body, "<li class=\"%s\">%s %s%s — %s</li>", class, mark, escHTML(i.Label), req, escHTML(i.Detail))
	}
	body.WriteString("</ul><h2>Evidence</h2>")
	for _, a := range v.Artifacts {
		fmt.Fprintf(&body, "<div class=art><h3>%s · %s · <code>%s</code></h3>", escHTML(string(a.Kind)), escHTML(a.Title), escHTML(string(a.Status)))
		if a.ContentSHA256 != nil {
			fmt.Fprintf(&body, "<p class=sha><code>sha256:%s</code></p>", escHTML(*a.ContentSHA256))
		}
		pv := artifactPreview(a)
		if a.Kind.IsMedia() {
			ref := ""
			if a.ContentRef != nil {
				ref = *a.ContentRef
			}
			fmt.Fprintf(&body, "<p class=media>media: %s</p>", escHTML(ref))
		} else if pv != "" {
			fmt.Fprintf(&body, "<pre>%s</pre>", escHTML(pv))
		}
		body.WriteString("</div>")
	}
	return reportHTMLPrefix + escHTML(reportTitle(p)) + reportHTMLMiddle + body.String() + reportHTMLSuffix
}

const reportHTMLPrefix = `<!doctype html><html><head><meta charset=utf-8><title>Proof Pack — `

const reportHTMLMiddle = `</title><style>body{font:14px/1.5 -apple-system,Segoe UI,sans-serif;max-width:860px;margin:2rem auto;padding:0 1rem;color:#1c1c1e}code{background:#f2f2f7;padding:1px 4px;border-radius:4px}.meta{color:#555}.badge{display:inline-block;background:#eef;border-radius:10px;padding:1px 8px;font-size:12px;margin:2px}.contract{list-style:none;padding:0}.contract li{padding:2px 0}.contract .ok{color:#1a7f37}.contract .miss{color:#a40e26}.art{border:1px solid #e5e5ea;border-radius:8px;padding:8px 12px;margin:10px 0}.art h3{margin:.3rem 0;font-size:14px}pre{background:#1c1c1e;color:#e5e5ea;padding:10px;border-radius:6px;overflow:auto;max-height:420px;white-space:pre-wrap}.waived{background:#fff3cd;border:1px solid #ffe69c;padding:8px;border-radius:6px}.sha{color:#888;font-size:12px}</style></head><body>`

const reportHTMLSuffix = `</body></html>`
