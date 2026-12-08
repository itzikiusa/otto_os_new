package browser

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

type extractionInput struct{ ID, HTML, Selector string }
type extractionOutput struct {
	ID, Title, Readability, Markdown string
	DirectMarkdown                   string `json:"direct_markdown"`
	Matches                          []MatchedNode
	QueryError                       string `json:"query_error"`
}

func TestRejectedGoCandidateSourceExtractionOracle(t *testing.T) {
	if os.Getenv("OTTO_BROWSER_TEST_INEXACT_CANDIDATE") != "1" {
		t.Skip("rejected candidate differential; actual worker gates are separate")
	}
	testExtractionOracle(t, "testdata/extract-input.jsonl", "testdata/extract-output.jsonl", 20)
}
func TestRejectedGoCandidateExtraExtractionOracle(t *testing.T) {
	if os.Getenv("OTTO_BROWSER_TEST_INEXACT_CANDIDATE") != "1" {
		t.Skip("rejected candidate differential; actual worker gates are separate")
	}
	testExtractionOracle(t, "testdata/extract-extra-input.jsonl", "testdata/extract-extra-output.jsonl", 85)
}
func testExtractionOracle(t *testing.T, inputPath, outputPath string, count int) {
	in, err := os.Open(inputPath)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	inputs := map[string]extractionInput{}
	scan := bufio.NewScanner(in)
	scan.Buffer(nil, 5<<20)
	for scan.Scan() {
		var v extractionInput
		if err := json.Unmarshal(scan.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		inputs[v.ID] = v
	}
	if err := scan.Err(); err != nil {
		t.Fatal(err)
	}
	out, err := os.Open(outputPath)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	scan = bufio.NewScanner(out)
	scan.Buffer(nil, 10<<20)
	n := 0
	for scan.Scan() {
		var want extractionOutput
		if err := json.Unmarshal(scan.Bytes(), &want); err != nil {
			t.Fatal(err)
		}
		input, ok := inputs[want.ID]
		if !ok {
			t.Fatal("unknown oracle id", want.ID)
		}
		n++
		t.Run(want.ID, func(t *testing.T) {
			e := NewHTMLExtractor()
			p, err := e.Extract(context.Background(), "https://fixture.test/", input.HTML, true, "fallback")
			if err != nil {
				t.Fatal(err)
			}
			for _, pair := range []struct{ name, got, want string }{{"title", p.Title, want.Title}, {"readability", Readability(input.HTML), want.Readability}, {"markdown", p.Markdown, want.Markdown}, {"direct_markdown", HTMLToMarkdown(input.HTML), want.DirectMarkdown}} {
				if pair.got != pair.want {
					t.Errorf("%s mismatch gotlen=%d wantlen=%d got=%q want=%q", pair.name, len(pair.got), len(pair.want), prefix(pair.got), prefix(pair.want))
				}
			}
			got, err := e.Query(context.Background(), input.HTML, input.Selector)
			if want.QueryError != "" {
				if err == nil || err.Error() != want.QueryError {
					t.Fatalf("query error got=%v want=%s", err, want.QueryError)
				}
			} else if err != nil || !reflect.DeepEqual(got, want.Matches) {
				g, _ := json.Marshal(got)
				w, _ := json.Marshal(want.Matches)
				t.Errorf("query goterr=%v gotlen=%d wantlen=%d got=%s want=%s", err, len(got), len(want.Matches), difference(string(g), string(w)), difference(string(w), string(g)))
			}
		})
	}
	if err := scan.Err(); err != nil {
		t.Fatal(err)
	}
	if n != count {
		t.Fatal("oracle rows", n)
	}
}
func prefix(s string) string {
	if len(s) > 160 {
		return s[:160] + "…"
	}
	return s
}
func TestExtractionContextAndUnboundedNominalQueryQuirk(t *testing.T) {
	e := NewHTMLExtractor()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := e.Extract(ctx, "u", "<p>x</p>", true, "fallback"); err == nil {
		t.Fatal("cancelled extraction")
	}
	matches, err := e.Query(context.Background(), "<p>"+strings.Repeat("x", QueryTotalBytes+20)+"</p>", "p")
	if err != nil || len(matches) != 1 || len(matches[0].Text) != QueryTotalBytes || len(matches[0].Text)+len(matches[0].OuterHTML) <= QueryTotalBytes {
		t.Fatal("source nominal aggregate overshoot changed", err)
	}
}

func difference(a, b string) string {
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	start := i - 40
	if start < 0 {
		start = 0
	}
	end := i + 120
	if end > len(a) {
		end = len(a)
	}
	return a[start:end]
}
