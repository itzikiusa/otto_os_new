package sqlast

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func htmlEnvelope(result any) json.RawMessage {
	return mustJSON(map[string]any{"html_parser_version": map[string]any{"wrapper": 1, "scraper": "0.29.0", "ego_tree": "0.11.1", "html5ever": "0.40.1"}, "html": result})
}
func TestHTMLControlAndResultStrictness(t *testing.T) {
	for _, op := range []string{"html_extract", "html_select", "html_check_selector", "html_markdown"} {
		if _, err := DecodeRequest([]byte(`{"protocol":2,"id":1,"op":"` + op + `"}`)); err != nil {
			t.Fatal(op, err)
		}
		for _, extra := range []string{`,"dialect":"generic"`, `,"pattern":"x"`, `,"op":"` + op + `"`} {
			if _, err := DecodeRequest([]byte(`{"protocol":2,"id":1,"op":"` + op + `"` + extra + `}`)); err == nil {
				t.Fatal("bad control", op, extra)
			}
		}
	}
	good := htmlEnvelope(map[string]any{"title": "T", "readability": "<p>x</p>", "markdown": "x", "direct_markdown": "x"})
	if _, err := decodeHTMLExtract(good); err != nil {
		t.Fatal(err)
	}
	bad := []string{`null`, `{}`, strings.Replace(string(good), `"wrapper":1`, `"wrapper":2`, 1), strings.Replace(string(good), `"scraper":"0.29.0"`, `"scraper":"old"`, 1), strings.Replace(string(good), `"title":"T"`, `"title":null`, 1), strings.Replace(string(good), `"title":"T"`, `"title":"T","title":"x"`, 1), strings.Replace(string(good), `"title":"T"`, `"title":"T","extra":1`, 1)}
	for _, raw := range bad {
		if _, err := decodeHTMLExtract([]byte(raw)); !errors.Is(err, ErrProtocol) {
			t.Fatal("accepted", raw, err)
		}
	}
	for _, body := range []any{map[string]any{"matches": []any{}, "error": nil}, map[string]any{"matches": nil, "error": "bad selector \"[\": EndOfLine"}} {
		if _, _, err := decodeHTMLSelect(htmlEnvelope(body)); err != nil {
			t.Fatal(err)
		}
	}
	for _, body := range []any{map[string]any{"matches": nil, "error": nil}, map[string]any{"matches": []any{}, "error": "bad"}, map[string]any{"matches": []any{map[string]any{"selector": "p", "outer_html": "<p>x</p>"}}, "error": nil}, map[string]any{"matches": []any{map[string]any{"selector": 1, "outer_html": "x", "text": "x"}}, "error": nil}} {
		if _, _, err := decodeHTMLSelect(htmlEnvelope(body)); !errors.Is(err, ErrProtocol) {
			t.Fatal("accepted select", body, err)
		}
	}
}

type htmlPeer struct {
	starts, killed, waited atomic.Int32
	corrupt, hang          bool
	seen                   chan map[string]string
}

func (p *htmlPeer) start(context.Context, string) (Worker, error) {
	number := p.starts.Add(1)
	input, peerInput := io.Pipe()
	peerOutput, output := io.Pipe()
	w := &fixtureWorker{input: peerInput, output: peerOutput, peerIn: input, peerOut: output, done: make(chan struct{}), killed: &p.killed, waited: &p.waited}
	go func() {
		for {
			raw, err := ReadFrame(input, MaxChunkBytes)
			if err != nil {
				return
			}
			req, err := DecodeRequest(raw)
			if err != nil {
				return
			}
			var result json.RawMessage
			if req.Op == "hello" {
				result = mustJSON(map[string]any{"parser_version": ParserVersion})
			} else {
				body, err := io.ReadAll(NewChunkReader(input, MaxChunkBytes))
				if err != nil {
					return
				}
				var request map[string]string
				if json.Unmarshal(body, &request) != nil {
					return
				}
				request["op"] = req.Op
				if p.seen != nil {
					p.seen <- request
				}
				if p.hang && number == 1 {
					<-w.done
					return
				}
				if p.corrupt && number == 1 {
					result = mustJSON(map[string]any{"html": nil})
				} else {
					switch req.Op {
					case "html_extract":
						result = htmlEnvelope(map[string]any{"title": "T", "readability": "<p>x</p>", "markdown": "x", "direct_markdown": "x"})
					case "html_select":
						result = htmlEnvelope(map[string]any{"matches": []any{}, "error": nil})
					case "html_check_selector":
						result = htmlEnvelope(map[string]any{"error": "selector is required"})
					case "html_markdown":
						result = htmlEnvelope(map[string]any{"text": "x"})
					default:
						return
					}
				}
			}
			if writeResponse(output, Response{Protocol: ProtocolVersion, ID: req.ID, Result: result}) != nil {
				return
			}
		}
	}()
	return w, nil
}
func TestHTMLClientChunkingReuseAndSourceErrors(t *testing.T) {
	p := &htmlPeer{seen: make(chan map[string]string, 4)}
	c, err := NewClient(testOptions(p.start))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	large := strings.Repeat("é", 100000)
	v, err := c.ExtractHTML(context.Background(), large)
	if err != nil || v.Title != "T" {
		t.Fatal(v, err)
	}
	if got := <-p.seen; got["html"] != large {
		t.Fatal("HTML changed")
	}
	selector := strings.Repeat("x", 100000)
	matches, err := c.SelectHTML(context.Background(), "<p>x</p>", selector)
	if err != nil || matches == nil || len(matches) != 0 {
		t.Fatal(matches, err)
	}
	if got := <-p.seen; got["selector"] != selector {
		t.Fatal("selector was clipped")
	}
	err = c.CheckHTMLSelector(context.Background(), "")
	var syntax *HTMLSelectorError
	if !errors.As(err, &syntax) || syntax.Message != "selector is required" {
		t.Fatal(err)
	}
	<-p.seen
	if got, err := c.MarkdownHTML(context.Background(), "<p>x</p>"); err != nil || got != "x" {
		t.Fatal(got, err)
	}
	<-p.seen
	if p.starts.Load() != 1 || p.killed.Load() != 0 {
		t.Fatal("syntax error restarted worker")
	}
	if _, err := c.ExtractHTML(context.Background(), string([]byte{0xff})); !errors.Is(err, ErrProtocol) {
		t.Fatal(err)
	}
}
func TestHTMLCorruptResultAndCancellationReap(t *testing.T) {
	for _, hang := range []bool{false, true} {
		p := &htmlPeer{corrupt: !hang, hang: hang}
		c, err := NewClient(testOptions(p.start))
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		_, err = c.ExtractHTML(ctx, "x")
		cancel()
		if hang && !errors.Is(err, context.DeadlineExceeded) || !hang && !errors.Is(err, ErrProtocol) {
			t.Fatal(err)
		}
		if got, err := c.MarkdownHTML(context.Background(), "x"); err != nil || got != "x" {
			t.Fatal(got, err)
		}
		if p.starts.Load() != 2 || p.killed.Load() != 1 || p.waited.Load() != 1 {
			t.Fatal("worker not reaped", p.starts.Load(), p.killed.Load(), p.waited.Load())
		}
		c.Close()
	}
}
