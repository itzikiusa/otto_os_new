package browserreader

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
)

const fixtureURL = "https://docs.example/guide/index.html"

func TestReaderFixtures(t *testing.T) {
	fixtures, err := os.ReadFile("testdata/reader.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name string `json:"name"`
		HTML string `json:"html"`
		Projection
	}
	if err := json.Unmarshal(fixtures, &cases); err != nil {
		t.Fatal(err)
	}
	for _, fixture := range cases {
		t.Run(fixture.Name, func(t *testing.T) {
			result, err := Extract(Input{HTML: fixture.HTML, PageURL: fixtureURL})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(result, fixture.Projection) {
				t.Fatalf("title %q, markdown %q, link proof %#v; expected %#v", result.Title, result.Markdown, result.Links, fixture.Projection)
			}
		})
	}
}

func TestReaderCapsRetainTextAndRejectUnsupportedDocuments(t *testing.T) {
	var html strings.Builder
	for index := range maxLinks + 20 {
		fmt.Fprintf(&html, "<p><a href='/docs/%d'>page-%d</a></p>", index, index)
	}
	result, err := Extract(Input{HTML: html.String(), PageURL: fixtureURL})
	if err != nil || len(result.Links) != maxLinks || !strings.Contains(result.Markdown, "page-219") ||
		strings.Count(result.Markdown, "](<") != maxLinks || strings.Contains(result.Markdown, "/docs/218") {
		t.Fatalf("link cap changed: %d links, %v", len(result.Links), err)
	}
	result, err = Extract(Input{
		HTML:    "<p>Visible</p>" + strings.Repeat("<div>", maxDepth+20) + "Too deep",
		PageURL: fixtureURL,
	})
	if err != nil || result.Markdown != "Visible" {
		t.Fatalf("nesting cap changed: %q, %v", result.Markdown, err)
	}

	for _, input := range []Input{
		{HTML: strings.Repeat("x", MaxHTMLBytes+1), PageURL: fixtureURL},
		{HTML: "NUL\x00", PageURL: fixtureURL},
		{HTML: "<template>Unqualified parsing edge</template>", PageURL: fixtureURL},
		{HTML: "body", PageURL: fixtureURL + "?query=yes"},
		{HTML: "body", PageURL: "https://ignored@example.test/"},
		{HTML: strings.Repeat("<a href='mailto:reader@example.test'>text</a>", maxLinkProof+1), PageURL: fixtureURL},
		{HTML: "<a href='/" + strings.Repeat("q", maxLinkBytes) + "'>text</a>", PageURL: fixtureURL},
	} {
		if projection, err := Extract(input); err == nil {
			t.Fatalf("expected host fallback, got title %q", projection.Title)
		}
	}
}
