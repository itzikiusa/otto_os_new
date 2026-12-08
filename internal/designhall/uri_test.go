package designhall

import (
	"strings"
	"testing"
)

// Source uri.rs::tests::parses_every_selector_and_node.
func TestURIParsesEverySelectorAndNode(t *testing.T) {
	u := ParseDesignURI("otto://design/a_7f3c@approved#view:hero")
	if u == nil || u.ArtifactID != "a_7f3c" || u.Version.Kind != VersionApproved || u.Node == nil || *u.Node != "view:hero" || u.String() != "otto://design/a_7f3c@approved#view:hero" {
		t.Fatalf("approved: %#v", u)
	}
	u = ParseDesignURI("otto://design/01HXYZ@v12")
	if u == nil || u.Version.Kind != VersionSeq || u.Version.Seq != 12 || u.Node != nil || u.PolicyFor("embeds") != "pinned" {
		t.Fatalf("seq: %#v", u)
	}
	u = ParseDesignURI("otto://design/01HXYZ@latest")
	if u == nil || u.PolicyFor("embeds") != "follow_latest" {
		t.Fatalf("latest: %#v", u)
	}
	u = ParseDesignURI("  otto://design/01HXYZ  ")
	if u == nil || u.Version.Kind != VersionDefault || u.PolicyFor("embeds") != "follow_approved" || u.PolicyFor("derived_from") != "pinned" || u.PolicyFor("describes") != "follow_latest" {
		t.Fatalf("default: %#v", u)
	}
}

// Source uri.rs::tests::rejects_malformed_references.
func TestURIRejectsMalformedReferences(t *testing.T) {
	for _, bad := range []string{"otto://design/", "otto://design/@approved", "otto://design/a@v0", "otto://design/a@vx", "otto://design/a@draft", "otto://design/a#", "https://example.com/a", "otto://design/a b", "otto://design/" + strings.Repeat("a", 65)} {
		if ParseDesignURI(bad) != nil {
			t.Errorf("%q parsed", bad)
		}
	}
}

// Source uri.rs::tests::scan_finds_references_in_free_text.
func TestURIScanFindsReferencesInFreeText(t *testing.T) {
	html := `<img src="otto://design/A1@approved#hero"> and <a href='otto://design/B2'>b</a>.
            see otto://design/C3#faq. broken: otto://design/@v1 end`
	hits := ScanDesignURIs(html)
	if len(hits) != 4 {
		t.Fatalf("hits=%#v", hits)
	}
	if hits[0].URI == nil || hits[0].URI.ArtifactID != "A1" || hits[0].URI.Node == nil || *hits[0].URI.Node != "hero" {
		t.Fatalf("first=%#v", hits[0])
	}
	if hits[1].URI == nil || hits[1].URI.ArtifactID != "B2" {
		t.Fatalf("second=%#v", hits[1])
	}
	if hits[2].URI == nil || hits[2].URI.Node == nil || *hits[2].URI.Node != "faq" {
		t.Fatalf("third=%#v", hits[2])
	}
	if hits[3].URI != nil {
		t.Fatalf("malformed=%#v", hits[3])
	}
	if !strings.HasPrefix(html[hits[0].Offset:], DesignURIPrefix) {
		t.Fatal("offset")
	}
}

// Source uri.rs::tests::scan_is_safe_on_multibyte_text_and_bounded.
func TestURIScanMultibyteAndBounded(t *testing.T) {
	hits := ScanDesignURIs("ünïcode → otto://design/Ä")
	if len(hits) != 1 || hits[0].URI != nil {
		t.Fatalf("multibyte=%#v", hits)
	}
	if got := len(ScanDesignURIs(strings.Repeat("otto://design/x ", 3000))); got != 2000 {
		t.Fatalf("cap=%d", got)
	}
}
func TestURISourceByteAndPunctuationEdges(t *testing.T) {
	for _, bad := range []string{"otto://design/a@v9223372036854775808", "otto://design/a#hero.", "otto://design/a#" + strings.Repeat("x", 129), "OTTO://design/a", "otto://design/a@V1", "otto://design/a\x00", "otto://design/a@v+1"} {
		if ParseDesignURI(bad) != nil {
			t.Errorf("accepted %q", bad)
		}
	}
	u := ParseDesignURI("\u0085otto://design/a@v0001#x:y.z\u0085")
	if u == nil || u.String() != "otto://design/a@v1#x:y.z" {
		t.Fatalf("canonical=%#v", u)
	}
	hits := ScanDesignURIs("α otto://design/a#x:.. then otto://design/@bad then otto://design/z")
	if len(hits) != 3 || hits[0].Offset != 3 || hits[0].URI == nil || *hits[0].URI.Node != "x" || hits[1].Malformed != "otto://design/" || hits[2].URI == nil {
		t.Fatalf("hits=%#v", hits)
	}
}
