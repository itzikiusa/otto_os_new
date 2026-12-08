package site

import (
	"strconv"
)

// Every source section family has its concrete markup here. Child blocks are
// selected by their source catalog role; authored copy is escaped by the same
// primitives used by the standalone renderer, never inserted as trusted HTML.
func sectionBody(ctx RenderContext, s Section) string {
	p := s.Props
	switch s.Block {
	case "nav/bar":
		nav := ""
		for _, b := range items(s, "item/link") {
			nav += `<a class="os-nav__link" href="` + Esc(SafeHref(Text(b.Props, "href"), ctx)) + `"><span>` + Esc(Text(b.Props, "label")) + `</span></a>`
		}
		if nav != "" {
			nav = `<nav class="os-nav__links" aria-label="Main">` + nav + `</nav>`
		}
		return `<div class="os-wrap os-nav__bar">` + logo(ctx, p) + nav + button(ctx, p, "cta_label", "cta_href", "primary", "os-btn--sm") + `</div>`
	case "hero/split", "hero/centered", "hero/fullbleed", "hero/stacked":
		m := media(ctx, s)
		eyebrow := Text(p, "eyebrow")
		if trim(eyebrow) == "" {
			eyebrow = ""
		} else {
			eyebrow = `<p class="os-eyebrow"><span>` + Esc(eyebrow) + `</span></p>`
		}
		textCol := `<div class="os-hero__text">` + eyebrow + textEl("h1", "os-h1", p, "headline", true) + textEl("p", "os-lead", p, "subhead", true) + actions(ctx, p) + textEl("p", "os-trust", p, "trust", false) + `</div>`
		grid, mediaCol := "", ""
		if m != "" {
			grid = " os-hero__grid--media"
			mediaCol = `<div class="os-hero__media">` + m + `</div>`
		}
		return deco + `<div class="os-wrap os-hero__grid` + grid + `">` + textCol + mediaCol + `</div>`
	case "features/grid":
		cards := ""
		for i, b := range items(s, "item/feature") {
			cards += feature(b, i)
		}
		return `<div class="os-wrap">` + head(p) + `<div class="os-grid">` + cards + `</div></div>`
	case "features/alternating":
		rows := ""
		for i, b := range items(s, "item/feature") {
			rows += `<div class="os-row os-item"` + iStyle(i) + `><div class="os-row__media">` + featureVisual(ctx, b) + `</div><div class="os-row__text">` + icon(Text(b.Props, "icon")) + textEl("h3", "os-h3", b.Props, "title", false) + textEl("p", "os-text", b.Props, "body", true) + `</div></div>`
		}
		return `<div class="os-wrap">` + head(p) + `<div class="os-rows">` + rows + `</div></div>`
	case "features/bento":
		cells := ""
		for i, b := range items(s, "item/feature") {
			lead, visual := "", icon(Text(b.Props, "icon"))
			if i == 0 {
				lead = " os-bento__lead"
				visual = `<div class="os-bento__visual">` + featureVisual(ctx, b) + `</div>`
			}
			cells += `<article class="os-card os-bento__cell os-item` + lead + `"` + iStyle(i) + `>` + visual + textEl("h3", "os-h3", b.Props, "title", false) + textEl("p", "os-text", b.Props, "body", true) + `</article>`
		}
		return `<div class="os-wrap">` + head(p) + `<div class="os-bento">` + cells + `</div></div>`
	case "features/steps":
		steps := ""
		for i, b := range items(s, "item/step") {
			steps += `<li class="os-step os-item"` + iStyle(i) + `><span class="os-step__n" aria-hidden="true">` + strconv.Itoa(i+1) + `</span>` + textEl("h3", "os-h3", b.Props, "title", false) + textEl("p", "os-text", b.Props, "body", true) + `</li>`
		}
		return `<div class="os-wrap">` + head(p) + `<ol class="os-steps">` + steps + `</ol></div>`
	case "features/stats":
		stats := ""
		for i, b := range items(s, "item/stat") {
			stats += `<div class="os-stat os-item"` + iStyle(i) + `>` + textEl("span", "os-stat__v", b.Props, "value", false) + textEl("span", "os-stat__l", b.Props, "label", false) + `</div>`
		}
		return deco + `<div class="os-wrap">` + head(p) + `<div class="os-stats">` + stats + `</div></div>`
	case "social/logos":
		list := ""
		for i, b := range items(s, "item/logo") {
			name := Text(b.Props, "name")
			inner := `<span>` + Esc(name) + `</span>`
			if src := SafeSrc(Text(b.Props, "image"), ctx); src != nil {
				inner = `<img class="os-logos__img" src="` + Esc(*src) + `" alt="` + Esc(name) + `" loading="lazy">`
			}
			list += `<li class="os-logos__item os-item"` + iStyle(i) + `>` + inner + `</li>`
		}
		return `<div class="os-wrap os-logos">` + textEl("p", "os-logos__label", p, "label", false) + `<ul class="os-logos__list">` + list + `</ul></div>`
	case "social/testimonials":
		cards := ""
		for i, b := range items(s, "item/testimonial") {
			cards += `<figure class="os-card os-quote os-item"` + iStyle(i) + `>` + textEl("blockquote", "os-quote__text", b.Props, "quote", true) + person(b.Props) + `</figure>`
		}
		return `<div class="os-wrap">` + head(p) + `<div class="os-quotes">` + cards + `</div></div>`
	case "social/quote":
		return `<div class="os-wrap"><figure class="os-bigquote">` + textEl("blockquote", "os-bigquote__text", p, "quote", true) + person(p) + `</figure></div>`
	case "pricing/tiers":
		tiers := ""
		for i, b := range items(s, "item/tier") {
			tiers += tier(ctx, b, i)
		}
		return `<div class="os-wrap">` + head(p) + `<div class="os-tiers">` + tiers + `</div></div>`
	case "pricing/compare":
		tiers := items(s, "item/tier")
		rows := []string{}
		for _, b := range tiers {
			for _, x := range Lines(b.Props, "features") {
				found := false
				for _, r := range rows {
					found = found || r == x
				}
				if !found {
					rows = append(rows, x)
				}
			}
		}
		th := ""
		for _, b := range tiers {
			period := Text(b.Props, "period")
			small := ""
			if period != "" {
				small = `<small>` + Esc(period) + `</small>`
			}
			hl := ""
			if flag(b.Props, "highlight", false) {
				hl = ` class="os-hl"`
			}
			th += `<th scope="col"` + hl + `><span class="os-compare__name">` + Esc(Text(b.Props, "name")) + `</span><span class="os-compare__price">` + Esc(Text(b.Props, "price")) + small + `</span></th>`
		}
		body := ""
		for _, row := range rows {
			cells := ""
			for _, b := range tiers {
				found := false
				for _, x := range Lines(b.Props, "features") {
					found = found || x == row
				}
				if found {
					cells += `<td>` + svg(iconPath("check"), "os-ico os-ico--yes") + `<span class="os-sr">Included</span></td>`
				} else {
					cells += `<td><span class="os-dash" aria-hidden="true">—</span><span class="os-sr">Not included</span></td>`
				}
			}
			body += `<tr><th scope="row">` + Esc(row) + `</th>` + cells + `</tr>`
		}
		foot := ""
		for _, b := range tiers {
			kind := "ghost"
			if flag(b.Props, "highlight", false) {
				kind = "primary"
			}
			foot += `<td>` + button(ctx, b.Props, "cta_label", "cta_href", kind, "os-btn--sm") + `</td>`
		}
		return `<div class="os-wrap">` + head(p) + `<div class="os-table-wrap"><table class="os-compare"><thead><tr><th scope="col"><span class="os-sr">Feature</span></th>` + th + `</tr></thead><tbody>` + body + `</tbody><tfoot><tr><td></td>` + foot + `</tr></tfoot></table></div></div>`
	case "pricing/single":
		return `<div class="os-wrap">` + head(p) + `<article class="os-card os-single"><div class="os-single__top">` + textEl("h3", "os-tier__name", p, "name", false) + textEl("span", "os-badge", p, "badge", false) + `</div>` + price(p) + checks(Lines(p, "features"), "os-checks os-checks--2") + button(ctx, p, "cta_label", "cta_href", "primary", "os-btn--block") + `</article></div>`
	case "faq/accordion":
		qa := ""
		for i, b := range items(s, "item/faq") {
			qa += `<details class="os-qa os-item"` + iStyle(i) + `><summary class="os-qa__q"><span>` + Esc(Text(b.Props, "question")) + `</span><span class="os-qa__icon" aria-hidden="true"></span></summary>` + textEl("p", "os-qa__a", b.Props, "answer", true) + `</details>`
		}
		return `<div class="os-wrap os-faq__grid"><div class="os-faq__head">` + head(p) + `</div><div class="os-faq__list">` + qa + `</div></div>`
	case "faq/grid":
		qa := ""
		for i, b := range items(s, "item/faq") {
			qa += `<div class="os-faqgrid__item os-item"` + iStyle(i) + `>` + textEl("dt", "os-h3", b.Props, "question", false) + textEl("dd", "os-text", b.Props, "answer", true) + `</div>`
		}
		return `<div class="os-wrap">` + head(p) + `<dl class="os-faqgrid">` + qa + `</dl></div>`
	case "cta/band":
		return deco + `<div class="os-wrap os-ctaband">` + textEl("h2", "os-h2 os-h2--xl", p, "headline", true) + textEl("p", "os-lead", p, "subhead", true) + actions(ctx, p) + `</div>`
	case "cta/split":
		action := trim(Text(p, "form_action"))
		ok := len(action) >= 8 && lowerASCII(action[:8]) == "https://"
		fid := Esc(s.ID + "-email")
		label := Text(p, "button_label")
		if label == "" {
			label = "Submit"
		}
		attrs, kind := "", "button"
		if ok {
			attrs = ` method="post" action="` + Esc(action) + `"`
			kind = "submit"
		}
		form := `<form class="os-form"` + attrs + `><label class="os-sr" for="` + fid + `">Email address</label><input class="os-input" id="` + fid + `" type="email" name="email" autocomplete="email" placeholder="` + Esc(Text(p, "placeholder")) + `"><button class="os-btn os-btn--primary" type="` + kind + `"><span>` + Esc(label) + `</span></button>` + textEl("p", "os-note", p, "note", false) + `</form>`
		return deco + `<div class="os-wrap os-ctasplit"><div class="os-ctasplit__text">` + textEl("h2", "os-h2", p, "headline", true) + textEl("p", "os-lead", p, "subhead", true) + `</div>` + form + `</div>`
	case "cta/card":
		return `<div class="os-wrap"><div class="os-card os-ctacard">` + deco + textEl("p", "os-kicker", p, "eyebrow", false) + textEl("h2", "os-h2", p, "headline", true) + textEl("p", "os-lead", p, "subhead", true) + `<div class="os-actions">` + button(ctx, p, "primary_label", "primary_href", "primary", "") + `</div></div></div>`
	case "content/text":
		paras := ""
		for _, x := range SplitParagraphs(Text(p, "body")) {
			paras += `<p>` + EscLines(x) + `</p>`
		}
		body := ""
		if paras != "" {
			body = `<div class="os-prose__body">` + paras + `</div>`
		}
		return `<div class="os-wrap os-prose">` + textEl("p", "os-kicker", p, "eyebrow", false) + textEl("h2", "os-h2", p, "heading", true) + body + `</div>`
	case "media/3d-embed":
		e := ""
		if list := items(s, "embed/3d"); len(list) > 0 {
			e = embed3D(ctx, list[0])
		}
		return `<div class="os-wrap">` + head(p) + `<div class="os-showcase">` + e + `</div></div>`
	case "media/video":
		poster := SafeSrc(Text(p, "poster"), ctx)
		frame := ""
		if src := SafeVideo(Text(p, "src")); src != nil {
			posterAttr := ""
			if poster != nil {
				posterAttr = ` poster="` + Esc(*poster) + `"`
			}
			frame = `<video class="os-video__el" controls preload="metadata" playsinline src="` + Esc(*src) + `"` + posterAttr + `></video>`
		} else {
			img := ""
			if poster != nil {
				img = `<img class="os-video__poster" src="` + Esc(*poster) + `" alt="" loading="lazy">`
			}
			frame = `<div class="os-video__empty" role="img" aria-label="Video placeholder">` + img + `<span class="os-play" aria-hidden="true">` + svg(playPath, "os-ico") + `</span></div>`
		}
		cap := textEl("figcaption", "os-caption", p, "caption", false)
		h, sub := textEl("h2", "os-h2", p, "heading", true), textEl("p", "os-sub", p, "subheading", true)
		header := ""
		if h != "" || sub != "" {
			header = `<header class="os-head">` + h + sub + `</header>`
		}
		return `<div class="os-wrap">` + header + `<figure class="os-video"><div class="os-video__frame">` + frame + `</div>` + cap + `</figure></div>`
	case "media/gallery":
		figs := ""
		for i, b := range items(s, "embed/image") {
			i := i
			figs += imageFigure(ctx, b, "os-gallery__item os-item", &i)
		}
		return `<div class="os-wrap">` + head(p) + `<div class="os-gallery">` + figs + `</div></div>`
	case "footer/columns":
		cols := ""
		for i, b := range items(s, "item/column") {
			title := Text(b.Props, "title")
			if title == "" {
				title = "Links"
			}
			li := ""
			for _, l := range Links(b.Props, "links") {
				li += `<li><a href="` + Esc(SafeHref(l.Href, ctx)) + `">` + Esc(l.Label) + `</a></li>`
			}
			cols += `<nav class="os-footer__col os-item" aria-label="` + Esc(title) + `"` + iStyle(i) + `>` + textEl("h3", "os-footer__title", b.Props, "title", false) + `<ul>` + li + `</ul></nav>`
		}
		return `<div class="os-wrap os-footer__grid"><div class="os-footer__brand">` + logo(ctx, p) + textEl("p", "os-text", p, "tagline", true) + `</div><div class="os-footer__cols">` + cols + `</div>` + textEl("p", "os-legal", p, "legal", false) + `</div>`
	case "footer/simple":
		nav := ""
		for _, l := range Links(p, "links") {
			nav += `<a href="` + Esc(SafeHref(l.Href, ctx)) + `">` + Esc(l.Label) + `</a>`
		}
		return `<div class="os-wrap os-footer__row">` + logo(ctx, p) + `<nav class="os-footer__inline" aria-label="Footer">` + nav + `</nav>` + textEl("p", "os-legal", p, "legal", false) + `</div>`
	}
	return ""
}
