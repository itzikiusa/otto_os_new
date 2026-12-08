package notebody

import (
	"reflect"
	"testing"
)

func TestScanBodyKeepsExactOrderAndLinkForms(t *testing.T) {
	body := "# Heading [[target]]\r\n![desc](a%20b.md#anchor) #first #Ελληνικά #123\n" +
		"`[[code]] #hidden` %% [[comment]] %% ![[path#^block|Shown]] #first\n" +
		"```` go\n#no [[skip]]\n```\n#still-skipped\n````\n[x](mailto:a) [literal](%FF)"
	got := Scan(body)
	if !reflect.DeepEqual(got.Tags, []string{"first", "Ελληνικά"}) {
		t.Fatalf("tags = %v", got.Tags)
	}
	if !reflect.DeepEqual(got.Headings, []Heading{{Level: 1, Text: "Heading [[target]]", Line: 0}}) {
		t.Fatalf("headings = %v", got.Headings)
	}
	if len(got.Links) != 4 || got.Links[0].RawTarget != "target" || got.Links[1].RawTarget != "a b.md" ||
		got.Links[2].Kind != "embed" || *got.Links[2].Anchor != "^block" || *got.Links[2].Alias != "Shown" || got.Links[3].RawTarget != "%FF" {
		t.Fatalf("links = %+v", got.Links)
	}
	if got.WordCount != 23 {
		t.Fatalf("word count = %d", got.WordCount)
	}
}
