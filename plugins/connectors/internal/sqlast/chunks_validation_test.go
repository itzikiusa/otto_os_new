package sqlast

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
)

func TestChunkedErrorEnvelopeRejectsInvalidKindsAndNullMessage(t *testing.T) {
	for _, body := range []string{`{"kind":"mystery","message":"synthetic"}`, `{"kind":"syntax","message":null}`} {
		var wire bytes.Buffer
		header := []byte(`{"protocol":2,"id":9,"status":"error"}`)
		if err := WriteFrame(&wire, header, MaxChunkBytes); err != nil {
			t.Fatal(err)
		}
		if err := WriteChunks(&wire, bytes.NewReader([]byte(body)), MaxChunkBytes); err != nil {
			t.Fatal(err)
		}
		if _, err := readResponse(&wire, 9); !errors.Is(err, ErrProtocol) {
			t.Errorf("malformed error envelope accepted instead of protocol failure: %v", err)
		}
	}
}
func TestChunkedResultRejectsInvalidUnicode(t *testing.T) {
	for _, body := range [][]byte{append(append([]byte(`{"text":"`), 0xff), []byte(`"}`)...), []byte(`{"text":"\ud800"}`)} {
		var wire bytes.Buffer
		if err := WriteFrame(&wire, []byte(`{"protocol":2,"id":9,"status":"result"}`), MaxChunkBytes); err != nil {
			t.Fatal(err)
		}
		if err := WriteChunks(&wire, bytes.NewReader(body), MaxChunkBytes); err != nil {
			t.Fatal(err)
		}
		got, err := readResponse(&wire, 9)
		if err == nil {
			var text struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal(got.Result, &text)
			t.Errorf("malformed Unicode result accepted (decoded byte length %d)", len(text.Text))
		}
	}
}

func malformedErrorStarter(starts, killed, waited *atomic.Int32) WorkerStarter {
	return func(context.Context, string) (Worker, error) {
		number := starts.Add(1)
		input, peerInput := io.Pipe()
		peerOutput, output := io.Pipe()
		worker := &fixtureWorker{input: peerInput, output: peerOutput, peerIn: input, peerOut: output, done: make(chan struct{}), killed: killed, waited: waited}
		go func() {
			parseCalls := 0
			for {
				raw, err := ReadFrame(input, MaxChunkBytes)
				if err != nil {
					return
				}
				var request Request
				if json.Unmarshal(raw, &request) != nil {
					return
				}
				if request.Op == "parse" || request.Op == "tokenize" {
					if _, err = io.Copy(io.Discard, NewChunkReader(input, MaxChunkBytes)); err != nil {
						return
					}
				}
				response := Response{Protocol: ProtocolVersion, ID: request.ID}
				switch request.Op {
				case "hello":
					response.Result = mustJSON(map[string]any{"parser_version": ParserVersion})
				case "parse":
					parseCalls++
					if number == 1 && parseCalls == 1 {
						response.Error = &WorkerError{Kind: "mystery", Message: "synthetic malformed worker"}
					} else {
						response.Result = mustJSON(map[string]any{"parser_version": ParserVersion, "statements": []any{}, "visit": []any{}})
					}
				case "tokenize":
					parseCalls++
					tokens := []any{}
					if number == 1 && parseCalls == 1 {
						tokens = []any{map[string]any{}}
					}
					response.Result = mustJSON(map[string]any{"parser_version": ParserVersion, "tokens": tokens, "lex_error": nil})
				default:
					return
				}
				if writeResponse(output, response) != nil {
					return
				}
			}
		}()
		return worker, nil
	}
}
func TestMalformedChunkedErrorPoisonsClientWorker(t *testing.T) {
	var starts, killed, waited atomic.Int32
	client, err := NewClient(testOptions(malformedErrorStarter(&starts, &killed, &waited)))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err = client.Parse(context.Background(), Generic, "SELECT 1"); !errors.Is(err, ErrProtocol) {
		t.Errorf("malformed private-worker error did not become protocol failure: %T", err)
	}
	if _, err = client.Parse(context.Background(), Generic, "SELECT 2"); err != nil {
		t.Fatal("next synthetic parse failed")
	}
	if starts.Load() != 2 {
		t.Errorf("malformed private-worker response reused poisoned process: starts=%d", starts.Load())
	}
}

func TestChunkedUnicodeValidationDoesNotIntroduceASTDepthLimit(t *testing.T) {
	body := []byte(`{"nested":` + strings.Repeat("[", 200) + `"\ud83e\udd80"` + strings.Repeat("]", 200) + `}`)
	var wire bytes.Buffer
	if err := WriteFrame(&wire, []byte(`{"protocol":2,"id":9,"status":"result"}`), MaxChunkBytes); err != nil {
		t.Fatal(err)
	}
	if err := WriteChunks(&wire, bytes.NewReader(body), MaxChunkBytes); err != nil {
		t.Fatal(err)
	}
	if _, err := readResponse(&wire, 9); err != nil {
		t.Fatalf("valid deep upstream JSON rejected: %v", err)
	}
	for _, valid := range []string{`"\\ud800"`, `"\ud83e\udd80"`, `"quoted\" text"`} {
		if !validWireJSON([]byte(valid)) {
			t.Fatalf("valid JSON string rejected: %s", valid)
		}
	}
}

func TestMalformedTokenDocumentDiscardsWorker(t *testing.T) {
	var starts, killed, waited atomic.Int32
	client, err := NewClient(testOptions(malformedErrorStarter(&starts, &killed, &waited)))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err = client.Tokenize(context.Background(), TokenizeRequest{Dialect: Generic, SQL: "SELECT 1"}); !errors.Is(err, ErrProtocol) {
		t.Fatalf("missing token fields published: %v", err)
	}
	if _, err = client.Tokenize(context.Background(), TokenizeRequest{Dialect: Generic, SQL: "SELECT 2"}); err != nil {
		t.Fatal(err)
	}
	if starts.Load() != 2 {
		t.Fatal("malformed token worker reused")
	}
}
