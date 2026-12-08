package site

import (
	"bytes"
	"encoding/json"
	"otto/internal/chronotime"
	"otto/internal/orderedjson"
	"reflect"
	"strings"
	"testing"
	"time"
)

func exportDoc(t *testing.T) SiteDoc {
	t.Helper()
	var d SiteDoc
	if e := json.Unmarshal([]byte(`{"type":"otto-site","version":1,"title":"Rewards+","pages":[{"id":"home","title":"Home","sections":[{"id":"nav","block":"nav/bar","props":{"logo":"acme"},"blocks":[{"id":"l1","block":"item/link","props":{"label":"Tiers","href":"page:tiers"}}]},{"id":"hero","block":"hero/split","props":{"headline":"Every purchase moves you up."},"blocks":[{"id":"card","block":"embed/3d","props":{"src":"otto://design/CARD@approved"}}]}]},{"id":"tiers","title":"Tiers","slug":"tiers"},{"id":"about","title":"About"}]}`), &d); e != nil {
		t.Fatal(e)
	}
	return d
}
func exportResolved() Resolved {
	v, s := int64(7), "CARD-V7"
	siteSeq, siteV := int64(14), "V14"
	poster := "assets/CARD-v7-poster.png"
	return Resolved{Theme: ThemeFromKit(kit(`{"$schema":"otto-brand/1","name":"Acme","color":{"primary":{"$value":"#5B3DF5"},"accent":{"$value":"#FFB547"}}}`)), Embeds: map[string]EmbedInfo{"otto://design/CARD@approved": {Title: "Rewards Card 3D", Seq: &v, Policy: "follow_approved", Poster: &poster}}, Files: []File{{poster, []byte{0x89, 0x50, 0x4e, 0x47}}}, Pinned: []PinnedRef{{Role: "site", URI: "otto://design/SITE@v14", ArtifactID: "SITE", VersionID: &siteV, Seq: &siteSeq, Title: "Rewards+", Policy: "pinned"}, {Role: "embed", URI: "otto://design/CARD@approved", ArtifactID: "CARD", VersionID: &s, Seq: &v, Title: "Rewards Card 3D", Policy: "follow_approved"}}}
}
func TestSourceStaticSitePagesStylesheetAssetsManifest(t *testing.T) {
	files, e := StaticFiles(exportDoc(t), exportResolved(), 150*1024*1024)
	if e != nil {
		t.Fatal(e)
	}
	names := []string{}
	get := func(n string) string {
		for _, f := range files {
			if f.Name == n {
				return string(f.Bytes)
			}
		}
		t.Fatal(n)
		return ""
	}
	for _, f := range files {
		names = append(names, f.Name)
	}
	if !reflect.DeepEqual(names, []string{"index.html", "tiers.html", "about.html", "site.css", "assets/CARD-v7-poster.png", "otto-publish.json"}) {
		t.Fatal(names)
	}
	h := get("index.html")
	for _, s := range []string{`<link rel="stylesheet" href="site.css">`, `href="tiers.html"`, `src="assets/CARD-v7-poster.png"`} {
		if !strings.Contains(h, s) {
			t.Fatal(s, h)
		}
	}
	css := get("site.css")
	a, b := strings.Index(css, "--brand-color-primary: #5B3DF5;"), strings.Index(css, ".os-site *")
	if a < 0 || b < a || !strings.Contains(css, "--os-primary: var(--brand-color-primary);") || !strings.Contains(css, "body { margin: 0;") {
		t.Fatal(css)
	}
	var pinned []PinnedRef
	if e = json.Unmarshal([]byte(get("otto-publish.json")), &pinned); e != nil {
		t.Fatal(e)
	}
	if PinnedRole(pinned, "site") == nil || *PinnedRole(pinned, "site").Seq != 14 || PinnedVersion(pinned, "otto://design/CARD@approved") == nil || *PinnedVersion(pinned, "otto://design/CARD@approved") != "CARD-V7" || PinnedVersion(pinned, "otto://design/SITE@v14") != nil {
		t.Fatal(pinned)
	}
}
func TestSourcePreviewInlineCSSAndRouteLinks(t *testing.T) {
	d := exportDoc(t)
	h := PreviewHTML(d, 0, exportResolved(), "/api/v1/design/artifacts/SITE/preview", "?publish=P1")
	for _, s := range []string{"<style>\n/* Otto Site Studio", `href="/api/v1/design/artifacts/SITE/preview/tiers?publish=P1"`, `class="os-logo" href="/api/v1/design/artifacts/SITE/preview?publish=P1"`} {
		if !strings.Contains(h, s) {
			t.Fatal(s, h)
		}
	}
	for _, c := range []struct {
		s    *string
		want int
	}{{nil, 0}, {ptr("tiers"), 1}, {ptr("about"), 2}, {ptr("nope"), -1}} {
		i := PageIndex(d, c.s)
		if (i == nil) != (c.want < 0) || i != nil && *i != c.want {
			t.Fatal(c, i)
		}
	}
	if PreviewSegment(d, 2) == nil || *PreviewSegment(d, 2) != "about" || ZIPName("Rewards+ landing page", 14) != "rewards-landing-page-v14.zip" {
		t.Fatal("names")
	}
}
func TestSourceArchiveCollisionAndOverheadBudget(t *testing.T) {
	d := exportDoc(t)
	d.Pages[1].Slug = ""
	d.Pages[1].ID = "index"
	if _, e := StaticFiles(d, exportResolved(), ^uint64(0)); e == nil {
		t.Fatal("collision accepted")
	}
	f := []File{{"a", []byte{1, 2, 3}}}
	if CheckArchiveBudget(f, 3) == nil || CheckArchiveBudget(f, 103) != nil {
		t.Fatal("overhead")
	}
	if _, e := StaticFiles(exportDoc(t), exportResolved(), 64); e == nil {
		t.Fatal("budget")
	}
}
func TestSourceZIPCRCAndByteRoundTrip(t *testing.T) {
	if CRC32([]byte("123456789")) != 0xcbf43926 || CRC32(nil) != 0 {
		t.Fatal("CRC")
	}
	files := []File{{"index.html", []byte("<!doctype html><p>Hi</p>")}, {"site.css", []byte(".os-site{}")}, {"assets/card-v7.png", []byte{0x89, 0x50, 0x4e, 0x47, 0, 1, 2, 255}}, {"empty.txt", []byte{}}, {"תמונה.html", []byte("שלום")}}
	when, _ := chronotime.FromTime(time.Date(2026, 9, 23, 10, 30, 20, 0, time.UTC))
	stamp := DOSDatetime(when)
	if stamp.Time != (10<<11)|(30<<5)|10 || stamp.Date != ((2026-1980)<<9)|(9<<5)|23 {
		t.Fatal(stamp)
	}
	z := WriteZIP(files, stamp)
	if !bytes.Equal(z[:4], []byte{0x50, 0x4b, 3, 4}) {
		t.Fatal("header")
	}
	back, ok := ReadZIP(z)
	if !ok || !reflect.DeepEqual(back, files) {
		t.Fatal(back, ok)
	}
	z[30+len("index.html")+2] ^= 255
	if _, ok = ReadZIP(z); ok {
		t.Fatal("CRC damage accepted")
	}
}

func kit(s string) any {
	v, e := orderedjson.Decode([]byte(s))
	if e != nil {
		panic(e)
	}
	return v
}
func ptr(s string) *string { return &s }

func TestManifestLiteralUnicodeAndSourceAssetCollisionOrder(t *testing.T) {
	r := exportResolved()
	r.Pinned[0].Title = "literal\u2028separator and \\u2028 text"
	r.Files = append(r.Files, File{"site.css", []byte("must not replace stylesheet")}, File{"assets/CARD-v7-poster.png", []byte("must not replace first asset")})
	files, e := StaticFiles(exportDoc(t), r, ^uint64(0))
	if e != nil {
		t.Fatal(e)
	}
	var manifest []byte
	for _, f := range files {
		if f.Name == "otto-publish.json" {
			manifest = f.Bytes
		}
		if f.Name == "site.css" && string(f.Bytes) == "must not replace stylesheet" {
			t.Fatal("replaced stylesheet")
		}
	}
	if !bytes.Contains(manifest, []byte("literal\u2028separator")) || !bytes.Contains(manifest, []byte(`\\u2028 text`)) {
		t.Fatal(string(manifest))
	}
	empty, e := StaticFiles(SiteDoc{}, Resolved{Theme: ThemeFromKit(nil)}, ^uint64(0))
	if e != nil || string(empty[len(empty)-1].Bytes) != "[]" {
		t.Fatal(empty, e)
	}
}
