package sqlast

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRegexControlAndResultStrictness(t *testing.T) {
	for _, raw := range []string{`{"protocol":2,"id":1,"op":"regex_is_match","pattern":""}`, `{"protocol":2,"id":1,"op":"regex_is_match","pattern":"\\p{Greek}+"}`} {
		if _, e := DecodeRequest([]byte(raw)); e != nil {
			t.Fatal(raw, e)
		}
	}
	for _, raw := range []string{`{"protocol":2,"id":1,"op":"regex_is_match"}`, `{"protocol":2,"id":1,"op":"regex_is_match","pattern":null}`, `{"protocol":2,"id":1,"op":"regex_is_match","pattern":1}`, `{"protocol":2,"id":1,"op":"regex_is_match","pattern":"a","pattern":"b"}`, `{"protocol":2,"id":1,"op":"regex_is_match","pattern":"a","dialect":"generic"}`, `{"protocol":2,"id":1,"op":"regex_is_match","pattern":"\ud800"}`} {
		if _, e := DecodeRequest([]byte(raw)); e == nil {
			t.Fatal("accepted", raw)
		}
	}
	for _, raw := range []string{`{"regex_version":"1.13.1","matched":true,"error":null}`, `{"regex_version":"1.13.1","matched":false,"error":null}`, `{"regex_version":"1.13.1","matched":null,"error":"invalid regular expression"}`, `{"regex_version":"1.13.1","matched":null,"error":"pattern is longer than 1000 characters"}`} {
		if _, _, e := decodeRegexResult([]byte(raw)); e != nil {
			t.Fatal(raw, e)
		}
	}
	for _, raw := range []string{`null`, `{}`, `{"regex_version":"1.13.1","matched":false}`, `{"regex_version":"1.13.1","matched":null,"error":null}`, `{"regex_version":"1.13.1","matched":true,"error":"invalid regular expression"}`, `{"regex_version":"1.13.1","matched":"true","error":null}`, `{"regex_version":null,"matched":true,"error":null}`, `{"regex_version":"1.0.0","matched":true,"error":null}`, `{"regex_version":"1.13.1","matched":null,"error":"private pattern"}`, `{"regex_version":"1.13.1","matched":false,"matched":true,"error":null}`, `{"regex_version":"1.13.1","matched":true,"error":null,"unknown":false}`} {
		if _, _, e := decodeRegexResult([]byte(raw)); e == nil {
			t.Fatal("accepted", raw)
		}
	}
}

type regexPeer struct {
	starts, killed, waited atomic.Int32
	hang                   bool
	corrupt                bool
	seen                   chan []string
	hold                   chan struct{}
	entered                chan struct{}
}

func (p *regexPeer) start(context.Context, string) (Worker, error) {
	number := p.starts.Add(1)
	input, peerInput := io.Pipe()
	peerOutput, output := io.Pipe()
	w := &fixtureWorker{input: peerInput, output: peerOutput, peerIn: input, peerOut: output, done: make(chan struct{}), killed: &p.killed, waited: &p.waited}
	go func() {
		for {
			raw, e := ReadFrame(input, MaxChunkBytes)
			if e != nil {
				return
			}
			req, e := DecodeRequest(raw)
			if e != nil {
				return
			}
			var control map[string]json.RawMessage
			if json.Unmarshal(raw, &control) != nil {
				return
			}
			var body []byte
			if req.Op == "parse" || req.Op == "tokenize" || req.Op == "format" || req.Op == "regex_is_match" {
				body, e = io.ReadAll(NewChunkReader(input, MaxChunkBytes))
				if e != nil {
					return
				}
			}
			var result any
			switch req.Op {
			case "hello":
				result = map[string]any{"parser_version": ParserVersion}
			case "parse":
				result = map[string]any{"parser_version": ParserVersion, "statements": []any{}, "visit": []any{}}
			case "regex_is_match":
				if p.hold != nil && number == 1 {
					p.entered <- struct{}{}
					select {
					case <-p.hold:
					case <-w.done:
						return
					}
				}
				if p.hang && number == 1 {
					<-w.done
					return
				}
				var pattern string
				if json.Unmarshal(control["pattern"], &pattern) != nil {
					return
				}
				if p.seen != nil {
					p.seen <- []string{pattern, string(body)}
				}
				if p.corrupt && number == 1 {
					result = map[string]any{"regex_version": "1.13.1", "matched": true}
				} else if pattern == "[" {
					result = map[string]any{"regex_version": "1.13.1", "matched": nil, "error": "invalid regular expression"}
				} else {
					result = map[string]any{"regex_version": "1.13.1", "matched": true, "error": nil}
				}
			default:
				return
			}
			if e = writeResponse(output, Response{Protocol: ProtocolVersion, ID: req.ID, Result: mustJSON(result)}); e != nil {
				return
			}
		}
	}()
	return w, nil
}
func TestClientRegexPreservesSourceByteBoundsAndWorkerReuse(t *testing.T) {
	peer := &regexPeer{seen: make(chan []string, 3)}
	client, e := NewClient(testOptions(peer.start))
	if e != nil {
		t.Fatal(e)
	}
	defer client.Close()
	var matcher RegexMatcher = client
	if _, e = matcher.IsMatch(context.Background(), strings.Repeat("é", 501), "x"); e == nil {
		t.Fatal("accepted1002patternbytes")
	} else {
		var re *RegexError
		if !errors.As(e, &re) || e.Error() != "pattern is longer than 1000 characters" {
			t.Fatal(e)
		}
	}
	if peer.starts.Load() != 0 {
		t.Fatal("oversizepattern spawnedworker")
	}
	hay := strings.Repeat("a", (1<<20)-1) + "éz"
	matched, e := matcher.IsMatch(context.Background(), strings.Repeat("é", 500), hay)
	if e != nil || !matched {
		t.Fatal(matched, e)
	}
	seen := <-peer.seen
	if len(seen[0]) != 1000 || len(seen[1]) != (1<<20)-1 {
		t.Fatal(len(seen[0]), len(seen[1]))
	}
	if _, e = client.Parse(context.Background(), Generic, "SELECT fixture"); e != nil {
		t.Fatal(e)
	}
	if _, e = matcher.IsMatch(context.Background(), "[", "x"); e == nil {
		t.Fatal("compilefailuremissing")
	} else {
		var re *RegexError
		if !errors.As(e, &re) || e.Error() != "invalid regular expression" {
			t.Fatal(e)
		}
	}
	<-peer.seen
	if _, e = client.Parse(context.Background(), Generic, "SELECT next"); e != nil {
		t.Fatal(e)
	}
	if peer.starts.Load() != 1 || peer.killed.Load() != 0 {
		t.Fatal(peer.starts.Load(), peer.killed.Load())
	}
	for _, bad := range [][2]string{{string([]byte{0xff}), "x"}, {"x", string([]byte{0xff})}} {
		if _, e = matcher.IsMatch(context.Background(), bad[0], bad[1]); !errors.Is(e, ErrProtocol) {
			t.Fatal(e)
		}
	}
}
func TestClientRegexMalformedResultEvictsAndSQLRestarts(t *testing.T) {
	peer := &regexPeer{corrupt: true}
	client, e := NewClient(testOptions(peer.start))
	if e != nil {
		t.Fatal(e)
	}
	defer client.Close()
	if _, e = client.IsMatch(context.Background(), "x", "x"); !errors.Is(e, ErrProtocol) {
		t.Fatal(e)
	}
	if _, e = client.Parse(context.Background(), Generic, "SELECT fixture"); e != nil {
		t.Fatal(e)
	}
	if peer.starts.Load() != 2 || peer.killed.Load() != 1 || peer.waited.Load() != 1 {
		t.Fatal(peer.starts.Load(), peer.killed.Load(), peer.waited.Load())
	}
}
func TestClientRegexCancellationReapsAndSQLRestarts(t *testing.T) {
	peer := &regexPeer{hang: true}
	client, e := NewClient(testOptions(peer.start))
	if e != nil {
		t.Fatal(e)
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, e = client.IsMatch(ctx, "x", "x"); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
	if _, e = client.Parse(context.Background(), Generic, "SELECT fixture"); e != nil {
		t.Fatal(e)
	}
	if peer.starts.Load() != 2 || peer.killed.Load() != 1 || peer.waited.Load() != 1 {
		t.Fatal(peer.starts.Load(), peer.killed.Load(), peer.waited.Load())
	}
}

func TestActualPrivateWorkerRustRegexCorpus(t *testing.T) {
	binary := os.Getenv("OTTO_SQL_AST_TEST_BINARY")
	if binary == "" {
		t.Skip("actual sharedworker requires explicitly coordinator-built fixture binary")
	}
	client, e := NewClient(ClientOptions{Executable: binary, RequestTimeout: 5 * time.Second, IdleTimeout: time.Second, QueueCapacity: 2})
	if e != nil {
		t.Fatal(e)
	}
	defer client.Close()
	raw, e := os.ReadFile("testdata/regex-compat.json")
	if e != nil {
		t.Fatal(e)
	}
	var cases []struct {
		Name, Pattern, Haystack string
		Accept, Match           bool
	}
	if e = json.Unmarshal(raw, &cases); e != nil {
		t.Fatal(e)
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			matched, e := client.IsMatch(context.Background(), tc.Pattern, tc.Haystack)
			if tc.Accept {
				if e != nil || matched != tc.Match {
					t.Fatal(matched, e)
				}
			} else {
				var source *RegexError
				if !errors.As(e, &source) || source.Error() != "invalid regular expression" {
					t.Fatal(matched, e)
				}
				if _, e = client.Parse(context.Background(), Generic, "SELECT 1"); e != nil {
					t.Fatal("invalidregexpoisonedSQL", e)
				}
			}
		})
	}
	if _, e = client.IsMatch(context.Background(), `\w{1000}`, "x"); e == nil || e.Error() != "invalid regular expression" {
		t.Fatal("source compiled1MiBsize bound lost", e)
	}
}

func TestClientMixedQueueCanceledRegexNeverExecutes(t *testing.T) {
	peer := &regexPeer{hold: make(chan struct{}), entered: make(chan struct{}, 1), seen: make(chan []string, 3)}
	client, e := NewClient(testOptions(peer.start))
	if e != nil {
		t.Fatal(e)
	}
	defer client.Close()
	active := make(chan error, 1)
	go func() {
		matched, e := client.IsMatch(context.Background(), "active", "body")
		if e == nil && !matched {
			e = errors.New("wrong active result")
		}
		active <- e
	}()
	select {
	case <-peer.entered:
	case <-time.After(time.Second):
		t.Fatal("peer didnotreceiveactive")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, e = client.IsMatch(ctx, "must_not_run", "body"); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
	next := make(chan error, 1)
	go func() { _, e := client.Parse(context.Background(), Generic, "SELECT next"); next <- e }()
	close(peer.hold)
	if e = <-active; e != nil {
		t.Fatal(e)
	}
	if e = <-next; e != nil {
		t.Fatal(e)
	}
	if peer.starts.Load() != 1 || peer.killed.Load() != 0 {
		t.Fatal(peer.starts.Load(), peer.killed.Load())
	}
	if len(peer.seen) != 1 {
		t.Fatal("queuedcanceledregexwasexecuted", len(peer.seen))
	}
	if got := <-peer.seen; got[0] != "active" {
		t.Fatal(got)
	}
}
