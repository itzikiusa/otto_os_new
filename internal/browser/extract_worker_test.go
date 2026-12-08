package browser

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"otto/internal/sqlast"
	"reflect"
	"testing"
	"time"
)

func TestActualHTMLWorkerSourceOracle(t *testing.T) {
	binary := os.Getenv("OTTO_SQL_AST_TEST_BINARY")
	if binary == "" {
		t.Skip("requires coordinator-built actual dependency worker")
	}
	client, err := sqlast.NewClient(sqlast.ClientOptions{Executable: binary, RequestTimeout: 10 * time.Second, IdleTimeout: time.Second, QueueCapacity: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	extractor, err := NewParserExtractor(client)
	if err != nil {
		t.Fatal(err)
	}
	for _, set := range []struct {
		input, output string
		count         int
	}{{"testdata/extract-input.jsonl", "testdata/extract-output.jsonl", 20}, {"testdata/extract-extra-input.jsonl", "testdata/extract-extra-output.jsonl", 85}, {"testdata/css-diagnostic-input.jsonl", "testdata/css-diagnostic-output.jsonl", 56}} {
		in, err := os.Open(set.input)
		if err != nil {
			t.Fatal(err)
		}
		scan := bufio.NewScanner(in)
		scan.Buffer(nil, 5<<20)
		inputs := map[string]extractionInput{}
		for scan.Scan() {
			var v extractionInput
			if json.Unmarshal(scan.Bytes(), &v) != nil {
				t.Fatal("input JSON")
			}
			inputs[v.ID] = v
		}
		in.Close()
		if scan.Err() != nil {
			t.Fatal(scan.Err())
		}
		out, err := os.Open(set.output)
		if err != nil {
			t.Fatal(err)
		}
		scan = bufio.NewScanner(out)
		scan.Buffer(nil, 10<<20)
		count := 0
		for scan.Scan() {
			var want extractionOutput
			if json.Unmarshal(scan.Bytes(), &want) != nil {
				t.Fatal("source oracle JSON")
			}
			input, ok := inputs[want.ID]
			if !ok {
				t.Fatal(want.ID)
			}
			count++
			t.Run(want.ID, func(t *testing.T) {
				actual, err := client.ExtractHTML(context.Background(), input.HTML)
				if err != nil {
					t.Fatal(err)
				}
				for _, pair := range []struct{ name, got, want string }{{"title", actual.Title, want.Title}, {"readability", actual.Readability, want.Readability}, {"markdown", actual.Markdown, want.Markdown}, {"direct_markdown", actual.DirectMarkdown, want.DirectMarkdown}} {
					if pair.got != pair.want {
						t.Errorf("%s gotlen%d wantlen%d got=%q want=%q", pair.name, len(pair.got), len(pair.want), difference(pair.got, pair.want), difference(pair.want, pair.got))
					}
				}
				page, err := extractor.Extract(context.Background(), "https://private-fixture.invalid/", input.HTML, true, "fallback")
				if err != nil || page.Title != want.Title || page.Markdown != want.Markdown || page.HTML != input.HTML || !page.Degraded || page.Engine != "fallback" {
					t.Fatal("actual adapter", err)
				}
				matches, err := extractor.Query(context.Background(), input.HTML, input.Selector)
				if want.QueryError != "" {
					if err == nil || err.Error() != want.QueryError {
						t.Fatalf("query error got%v want%s", err, want.QueryError)
					}
				} else if err != nil || !reflect.DeepEqual(matches, want.Matches) {
					t.Fatalf("query order/value/byte mismatch err%v got%d want%d", err, len(matches), len(want.Matches))
				}
				direct, err := client.MarkdownHTML(context.Background(), input.HTML)
				if err != nil || direct != want.DirectMarkdown {
					t.Fatal("markdown op", err)
				}
			})
		}
		out.Close()
		if scan.Err() != nil {
			t.Fatal(scan.Err())
		}
		if count != set.count {
			t.Fatal("source row count", count, set.count)
		}
	}
	// Source check_selector has deliberately different wording from select.
	for _, tc := range []struct{ selector, want string }{{"", "selector is required"}, {"\t", "selector is required"}, {"[", `invalid CSS selector "[": EndOfLine`}} {
		if err := extractor.CheckSelector(context.Background(), tc.selector); err == nil || err.Error() != tc.want {
			t.Fatal("check selector", tc.selector, err)
		}
	}
	if err := extractor.CheckSelector(context.Background(), ":is(p,???)"); err != nil {
		t.Fatal("source forgiving selector", err)
	}
}
