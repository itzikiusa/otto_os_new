package sqlast

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fixtureWorker struct {
	input   *io.PipeWriter
	output  *io.PipeReader
	peerIn  *io.PipeReader
	peerOut *io.PipeWriter
	done    chan struct{}
	once    sync.Once
	killed  *atomic.Int32
	waited  *atomic.Int32
}

func (w *fixtureWorker) Stdin() io.WriteCloser { return w.input }
func (w *fixtureWorker) Stdout() io.ReadCloser { return w.output }
func (w *fixtureWorker) Kill() error {
	w.once.Do(func() {
		w.killed.Add(1)
		w.input.Close()
		w.output.Close()
		w.peerIn.Close()
		w.peerOut.Close()
		close(w.done)
	})
	return nil
}
func (w *fixtureWorker) Wait() error { <-w.done; w.waited.Add(1); return nil }
func fixtureStarter(starts, killed, waited *atomic.Int32, hangFirst bool, badVersion bool, corruptDocument ...bool) WorkerStarter {
	return func(ctx context.Context, path string) (Worker, error) {
		number := starts.Add(1)
		input, peerInput := io.Pipe()
		peerOutput, output := io.Pipe()
		w := &fixtureWorker{input: peerInput, output: peerOutput, peerIn: input, peerOut: output, done: make(chan struct{}), killed: killed, waited: waited}
		go func() {
			for {
				raw, err := ReadFrame(input, MaxChunkBytes)
				if err != nil {
					return
				}
				var req Request
				if json.Unmarshal(raw, &req) != nil {
					return
				}
				if req.Op == "parse" || req.Op == "tokenize" || req.Op == "format" {
					if _, err := io.Copy(io.Discard, NewChunkReader(input, MaxChunkBytes)); err != nil {
						return
					}
				}
				var result any
				switch req.Op {
				case "hello":
					version := ParserVersion
					if badVersion {
						version = "0.1.0"
					}
					result = map[string]any{"parser_version": version}
				case "parse":
					if hangFirst && number == 1 {
						<-w.done
						return
					}
					result = map[string]any{"parser_version": ParserVersion, "statements": []any{}, "visit": []any{}}
				case "format":
					result = map[string]string{"text": "SingleQuotedString(\"private literal\")"}
				case "tokenize":
					result = map[string]any{"parser_version": ParserVersion, "tokens": []any{}, "lex_error": nil}
				default:
					return
				}
				if len(corruptDocument) > 0 && corruptDocument[0] && number == 1 && req.Op == "parse" {
					result.(map[string]any)["parser_version"] = "unsupported"
				}
				if writeResponse(output, Response{Protocol: ProtocolVersion, ID: req.ID, Result: mustJSON(result)}) != nil {
					return
				}
			}
		}()
		return w, nil
	}
}
func mustJSON(value any) json.RawMessage { raw, _ := json.Marshal(value); return raw }
func testOptions(start WorkerStarter) ClientOptions {
	return ClientOptions{Executable: "/fixture-parser", RequestTimeout: time.Second, IdleTimeout: time.Hour, QueueCapacity: 2, Start: start}
}
func TestClientLazyReuseCloseAndNoSQLCapFallback(t *testing.T) {
	var starts, killed, waited atomic.Int32
	client, err := NewClient(testOptions(fixtureStarter(&starts, &killed, &waited, false, false)))
	if err != nil {
		t.Fatal(err)
	}
	if starts.Load() != 0 {
		t.Fatal("eager worker")
	}
	for i := 0; i < 2; i++ {
		doc, err := client.Parse(context.Background(), Generic, "")
		if err != nil || len(doc.Statements) != 0 {
			t.Fatalf("parse %+v %v", doc, err)
		}
	}
	if starts.Load() != 1 {
		t.Fatal(starts.Load())
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	client.Close()
	if killed.Load() != 1 || waited.Load() != 1 {
		t.Fatalf("kill/wait %d %d", killed.Load(), waited.Load())
	}
	if _, err := client.Parse(context.Background(), Generic, "SELECT 1"); !errors.Is(err, ErrClosed) {
		t.Fatal(err)
	}
}
func TestClientCancellationReapsWorkerAndNextRequestRestarts(t *testing.T) {
	var starts, killed, waited atomic.Int32
	client, err := NewClient(testOptions(fixtureStarter(&starts, &killed, &waited, true, false)))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := client.Parse(ctx, Postgres, "SELECT 1"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if _, err := client.Parse(context.Background(), Postgres, "SELECT 2"); err != nil {
		t.Fatal(err)
	}
	if starts.Load() != 2 || killed.Load() != 1 || waited.Load() != 1 {
		t.Fatalf("counts %d/%d/%d", starts.Load(), killed.Load(), waited.Load())
	}
}
func TestClientRejectsVersionAndIdleReaps(t *testing.T) {
	var starts, killed, waited atomic.Int32
	client, err := NewClient(testOptions(fixtureStarter(&starts, &killed, &waited, false, true)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Parse(context.Background(), Generic, "SELECT 1"); !errors.Is(err, ErrProtocol) {
		t.Fatalf("version error %v", err)
	}
	client.Close()
	if waited.Load() != 1 {
		t.Fatal(waited.Load())
	}
	options := testOptions(fixtureStarter(&starts, &killed, &waited, false, false))
	options.IdleTimeout = 10 * time.Millisecond
	client, err = NewClient(options)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err := client.Parse(context.Background(), Generic, "SELECT 1"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for waited.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if waited.Load() != 2 {
		t.Fatal("idle worker not reaped")
	}
}
func TestActualPrivateWorkerRoundTrip(t *testing.T) {
	path := os.Getenv("OTTO_SQL_AST_TEST_BINARY")
	if path == "" {
		t.Skip("actual worker integration requires explicitly built fixture binary")
	}
	client, err := NewClient(ClientOptions{Executable: path, RequestTimeout: 5 * time.Second, IdleTimeout: time.Second, QueueCapacity: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	doc, err := client.Parse(context.Background(), Postgres, "SELECT count(*) FROM shop.orders")
	if err != nil || len(doc.Statements) != 1 || doc.Statements[0].Kind != "Query" {
		t.Fatalf("actual parse %+v %v", doc, err)
	}
	text, err := client.Format(context.Background(), FormatRequest{Category: "value", Style: "debug", Node: json.RawMessage(`{"SingleQuotedString":"private literal"}`)})
	if err != nil || text != "SingleQuotedString(\"private literal\")" {
		t.Fatal(text, err)
	}
	tokens, err := client.Tokenize(context.Background(), TokenizeRequest{Dialect: Mysql, SQL: "LOAD DATA LOCAL INFILE 'x\\n' 'unterminated", Unescape: false, RetainPartial: true})
	if err != nil || tokens.LexError == nil || len(tokens.Tokens) == 0 {
		t.Fatalf("partial tokens %+v %v", tokens, err)
	}
}

func TestActualPrivateWorkerAcceptsSourceImportAboveOldCap(t *testing.T) {
	path := os.Getenv("OTTO_SQL_AST_TEST_BINARY")
	if path == "" {
		t.Skip("actual fixture binary required")
	}
	client, err := NewClient(ClientOptions{Executable: path, RequestTimeout: 5 * time.Second, IdleTimeout: time.Second, QueueCapacity: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	sql := "INSERT INTO imported(data) VALUES ('" + strings.Repeat("x", 3*1024*1024) + "')"
	document, err := client.Parse(context.Background(), Mysql, sql)
	if err != nil || len(document.Statements) != 1 || document.Statements[0].Kind != "Insert" {
		t.Fatalf("valid source import statement was rejected: %v", err)
	}
}

func TestCloseReleasesQueuedRequestsAndBoundsQueue(t *testing.T) {
	var starts, killed, waited atomic.Int32
	options := testOptions(fixtureStarter(&starts, &killed, &waited, true, false))
	options.QueueCapacity = 1
	client, err := NewClient(options)
	if err != nil {
		t.Fatal(err)
	}
	first := make(chan error, 1)
	second := make(chan error, 1)
	go func() { _, err := client.Parse(context.Background(), Generic, "SELECT 1"); first <- err }()
	deadline := time.Now().Add(time.Second)
	for starts.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	go func() { _, err := client.Parse(context.Background(), Generic, "SELECT 2"); second <- err }()
	deadline = time.Now().Add(time.Second)
	for len(client.jobs) == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if _, err := client.Parse(context.Background(), Generic, "SELECT 3"); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("unbounded queue: %v", err)
	}
	client.Close()
	for _, channel := range []chan error{first, second} {
		if err := <-channel; !errors.Is(err, ErrClosed) {
			t.Fatal(err)
		}
	}
	if len(client.jobs) != 0 {
		t.Fatal("closed client retains queued SQL bodies")
	}
	if killed.Load() != 1 || waited.Load() != 1 {
		t.Fatalf("inflight worker lifecycle %d/%d", killed.Load(), waited.Load())
	}
}

func TestMalformedASTDiscardsWorkerBeforeNextRequest(t *testing.T) {
	var starts, killed, waited atomic.Int32
	client, err := NewClient(testOptions(fixtureStarter(&starts, &killed, &waited, false, false, true)))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err := client.Parse(context.Background(), Generic, "SELECT 1"); !errors.Is(err, ErrProtocol) {
		t.Fatal(err)
	}
	if _, err := client.Parse(context.Background(), Generic, "SELECT 2"); err != nil {
		t.Fatal(err)
	}
	if starts.Load() != 2 {
		t.Fatalf("malformed document worker reused: %d starts", starts.Load())
	}
}
