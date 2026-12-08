package vault

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestSourceFrontmatter(t *testing.T) {
	n := ParseNote("---\ntype: Service\ntitle: Auth API\ndescription: Issues JWTs.\ntags: [auth, security]\naliases: [Auth]\ncustom_key: kept\n---\n\nBody here.\n")
	if !n.HasFrontmatter || n.ParseError || n.Title == nil || *n.Title != "Auth API" || n.OKFType == nil || *n.OKFType != "Service" || n.Description == nil || *n.Description != "Issues JWTs." || n.WordCount != 2 {
		t.Fatal(n)
	}
	if !reflect.DeepEqual(n.Tags, []string{"auth", "security"}) || !reflect.DeepEqual(n.Aliases, []string{"Auth"}) {
		t.Fatal(n)
	}
	var obj map[string]any
	if json.Unmarshal(n.Frontmatter, &obj) != nil || obj["custom_key"] != "kept" {
		t.Fatal(string(n.Frontmatter))
	}
	n = ParseNote("---\ntags: [api, \"#api\", auth, api]\naliases: \"a, b, a\"\n---\nx\n")
	if !reflect.DeepEqual(n.Tags, []string{"api", "auth"}) || !reflect.DeepEqual(n.Aliases, []string{"a", "b"}) {
		t.Fatal(n)
	}
	n = ParseNote("---\ntype: BigQuery Table\ndescription: This table contains information\n  wrapped onto a second line.\ntags:\n- one\n- two\n---\nx\n")
	if n.ParseError || !reflect.DeepEqual(n.Tags, []string{"one", "two"}) || n.Description == nil || !strings.Contains(*n.Description, "second line") {
		t.Fatal(n)
	}
	for _, src := range []string{"---\n: : : nope [\n---\nbody\n", "---\n[one,two]\n---\nx", "---\nscalar\n---\nx"} {
		n = ParseNote(src)
		if !n.HasFrontmatter || !n.ParseError || string(n.Frontmatter) != "null" {
			t.Fatal(n)
		}
	}
	n = ParseNote("# Just a heading\n\ntext\n")
	if n.HasFrontmatter || n.ParseError || len(n.Headings) != 1 || string(n.Frontmatter) != "null" {
		t.Fatal(n)
	}
}
func TestSourceWikilinkForms(t *testing.T) {
	n := ParseNote("See [[Notes/Target]] and [[Other|the alias]] and [[Third#Heading]] and [[Fourth#^blk42]] plus ![[img.png]].\n")
	l := n.Links
	if len(l) != 5 || l[0].RawTarget != "Notes/Target" || l[1].Alias == nil || *l[1].Alias != "the alias" || l[2].Anchor == nil || *l[2].Anchor != "Heading" || l[3].Anchor == nil || *l[3].Anchor != "^blk42" || l[4].Kind != "embed" {
		t.Fatal(l)
	}
	n = ParseNote("[[ ]] [[#self]] [[x| ]] [[y# ]] ")
	if len(n.Links) != 2 || n.Links[0].Alias != nil || n.Links[1].Anchor != nil {
		t.Fatal(n)
	}
}
func TestSourceMarkdownLinks(t *testing.T) {
	n := ParseNote("[customers](/tables/customers.md) then [users](users.md) then [ext](https://example.com) and [enc](my%20note.md) and [anchored](other.md#sec).\n")
	l := n.Links
	if len(l) != 4 || l[0].RawTarget != "/tables/customers.md" || l[0].Kind != "md" || l[0].Alias == nil || *l[0].Alias != "customers" || l[1].RawTarget != "users.md" || l[2].RawTarget != "my note.md" || l[3].Anchor == nil || *l[3].Anchor != "sec" {
		t.Fatal(l)
	}
	n = ParseNote("[x](#self) [x](mailto:a) [x](tel:1) [x](other://a) [a](<HTTP://odd>)")
	// The source contains("://") check also ignores angle-bracket targets.
	if len(n.Links) != 0 {
		t.Fatal(n)
	}
	if PercentDecode("x%FF%20") != "x%FF%20" || PercentDecode("a+b%20c") != "a+b c" || PercentDecode("%E2%82%AC") != "€" {
		t.Fatal("source all-or-original UTF8 decode")
	}
}
func TestSourceCodeCommentsTagsAndHeadings(t *testing.T) {
	n := ParseNote("```\n[[NotALink]] #nottag\n```\nInline `[[also not]]` but [[Real]] and #real.\n~~~\n[[fence2]]\n~~~\n")
	if len(n.Links) != 1 || n.Links[0].RawTarget != "Real" || !reflect.DeepEqual(n.Tags, []string{"real"}) {
		t.Fatal(n)
	}
	n = ParseNote("%%[[hidden]]%% visible [[Shown]] %% trailing [[gone]]\n")
	if len(n.Links) != 1 || n.Links[0].RawTarget != "Shown" {
		t.Fatal(n)
	}
	n = ParseNote("# Heading not tag\nwork on #project/alpha and (#beta) but not#inline nor #123\n")
	if !reflect.DeepEqual(n.Tags, []string{"project/alpha", "beta"}) {
		t.Fatal(n)
	}
	n = ParseNote("# One\ntext\n## Two\n```\n# not a heading\n```\n### Three\n")
	if !reflect.DeepEqual(n.Headings, []Heading{{1, "One", 0}, {2, "Two", 2}, {3, "Three", 6}}) {
		t.Fatal(n.Headings)
	}
	n = ParseNote("````\n```\n[[InFence]]\n```\n````\n`` a ` [[InSpan]] `` [[Real]] and a lone ` [[AlsoReal]]\n")
	if len(n.Links) != 2 || n.Links[0].RawTarget != "Real" || n.Links[1].RawTarget != "AlsoReal" {
		t.Fatal(n)
	}
	n = ParseNote("עברית [[קישור|כינוי]] וגם #תג-עברי טקסט\n")
	if len(n.Links) != 1 || n.Links[0].RawTarget != "קישור" || !reflect.DeepEqual(n.Tags, []string{"תג-עברי"}) {
		t.Fatal(n)
	}
}
func TestSourceRewriteBytePreservation(t *testing.T) {
	src := "---\ntitle: T\n---\nA [[Old Note|alias]] and [[Old Note#H]] and [txt](old%20note.md#s) here.\n```\n[[Old Note]] untouched\n```\nInline `[[Old Note]]` untouched, ![[Old Note]] embed.\n"
	out := RewriteLinks(src, func(kind, raw string) *string {
		if strings.EqualFold(raw, "old note") || strings.EqualFold(raw, "old note.md") {
			v := "New Note"
			if kind == "md" {
				v = "new note.md"
			}
			return &v
		}
		return nil
	})
	for _, want := range []string{"[[New Note|alias]]", "[[New Note#H]]", "[txt](new%20note.md#s)", "```\n[[Old Note]] untouched\n```", "`[[Old Note]]` untouched", "![[New Note]] embed"} {
		if !strings.Contains(out, want) {
			t.Fatal(want, out)
		}
	}
	if !strings.HasPrefix(out, "---\ntitle: T\n---\n") {
		t.Fatal(out)
	}
	for _, src := range []string{"---\na: 1\n---\nBody [[Keep]] and [x](keep.md) and #tag.\n\nmore\n", "---\r\na: 1\r\n---\r\nBody [[Keep]]\r\nmore\r\n", "---\na: 1\n...\nBody [[Keep]]\n", "---\na: 1\n---  \nBody [[Keep]]\n"} {
		if got := RewriteLinks(src, func(string, string) *string { return nil }); got != src {
			t.Fatalf("%q != %q", got, src)
		}
	}
	src = "---\r\ntitle: A\r\n...\r\nSee [[Old]].\r\n"
	out = RewriteLinks(src, func(_, raw string) *string {
		if raw == "Old" {
			v := "New"
			return &v
		}
		return nil
	})
	if out != "---\r\ntitle: A\r\n...\r\nSee [[New]].\r\n" {
		t.Fatalf("%q", out)
	}
	src = "[t](old.md \"Title\") and [a](<old.md>) and [h](old.md#sec \"T\")\n````\n```\n[[old]] and [x](old.md)\n```\n````\nafter `` a ` [[old]] `` and ``[[old]]`` then [[old]]\n"
	out = RewriteLinks(src, func(kind, raw string) *string {
		if raw == "old" || raw == "old.md" {
			v := "new"
			if kind == "md" {
				v = "new dir/new.md"
			}
			return &v
		}
		return nil
	})
	if !strings.HasPrefix(out, "[t](new%20dir/new.md \"Title\") and [a](<new dir/new.md>) and [h](new%20dir/new.md#sec \"T\")\n") || !strings.Contains(out, "````\n```\n[[old]] and [x](old.md)\n```\n````\n") || !strings.HasSuffix(out, "after `` a ` [[old]] `` and ``[[old]]`` then [[new]]\n") {
		t.Fatal(out)
	}
}
func TestSourceDerivedTitle(t *testing.T) {
	for _, tc := range []struct{ src, path, want string }{
		{"---\ntitle: Auth API\n---\n# Ignored H1\n", "services/auth.md", "Auth API"},
		{"# koala-smartsoft-go\n\nGroove reverse-integration host.\n", "koala-smartsoft-go/index.md", "koala-smartsoft-go"},
		{"# Endpoints\n\n* [x](x.md)\n", "koala-smartsoft-go/endpoints/index.md", "Endpoints"},
		{"## 2026-07-20\n\n* entry\n", "koala-smartsoft-go/log.md", "koala-smartsoft-go log"},
		{"just text, no headings\n", "koala-smartsoft-go/index.md", "koala-smartsoft-go"},
		{"no headings\n", "index.md", "index"}, {"no frontmatter, no h1\n", "services/auth.md", "auth"},
		{"no headings", "index.Md", "index.Md"},
	} {
		n := ParseNote(tc.src)
		if got := DeriveTitle(&n, tc.path); got != tc.want {
			t.Fatal(tc, got)
		}
	}
}
