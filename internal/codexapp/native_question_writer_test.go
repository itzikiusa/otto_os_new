//go:build darwin || linux

package codexapp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"
)

type checkedNativeResponder interface {
	RespondChecked(context.Context, json.RawMessage, any, func(context.Context) (func(), error)) error
}

func requireCheckedNativeResponder(t *testing.T, c *Client) checkedNativeResponder {
	t.Helper()
	r, ok := any(c).(checkedNativeResponder)
	if !ok {
		t.Fatal("native human response has no real writer-time authority lease")
	}
	return r
}

// An independently owned stdio subprocess. It retains only response IDs/count,
// never records or prints answer values, and uses the exact0.165 request shape.
func TestNativeQuestionWriterPeer(t *testing.T) {
	if os.Getenv("OTTO_NATIVE_QUESTION_WRITER_HELPER") != "1" {
		return
	}
	time.AfterFunc(20*time.Second, func() { os.Exit(74) })
	if e := runNativeQuestionWriterPeer(); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(73)
	}
	os.Exit(0)
}
func runNativeQuestionWriterPeer() error {
	if e := os.WriteFile(os.Getenv("OTTO_CODEXAPP_TEST_PID_FILE"), []byte(fmt.Sprint(os.Getpid())), 0600); e != nil {
		return e
	}
	r := bufio.NewReader(os.Stdin)
	read := func() (peerMessage, error) {
		line, e := r.ReadBytes('\n')
		if e != nil {
			return peerMessage{}, e
		}
		var m peerMessage
		e = json.Unmarshal(line, &m)
		return m, e
	}
	var out sync.Mutex
	send := func(v any) error { out.Lock(); defer out.Unlock(); return json.NewEncoder(os.Stdout).Encode(v) }
	first, e := read()
	if e != nil {
		return e
	}
	if first.Method != "initialize" {
		return errors.New("expected initialize")
	}
	var init struct {
		Capabilities *struct {
			ExperimentalAPI bool `json:"experimentalApi"`
		} `json:"capabilities"`
	}
	if e = json.Unmarshal(first.Params, &init); e != nil {
		return e
	}
	enabled := init.Capabilities != nil && init.Capabilities.ExperimentalAPI
	if os.Getenv("OTTO_NATIVE_QUESTION_WRITER_REJECT") == "1" {
		return send(map[string]any{"id": first.ID, "error": map[string]any{"code": -32600, "message": "experimental API unsupported"}})
	}
	if e = send(map[string]any{"id": first.ID, "result": map[string]any{"userAgent": "codex_cli_rs/0.165.0", "codexHome": os.Getenv("CODEX_HOME"), "platformFamily": "unix", "platformOs": "macos"}}); e != nil {
		return e
	}
	second, e := read()
	if e != nil {
		return e
	}
	if second.Method != "initialized" {
		return errors.New("expected initialized notification")
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		tick := time.NewTicker(time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				if _, e := os.Stat(os.Getenv("OTTO_NATIVE_QUESTION_WRITER_RESOLVE")); e == nil {
					_ = send(map[string]any{"method": "serverRequest/resolved", "params": map[string]any{"threadId": "question-thread", "requestId": 0}})
					return
				}
			}
		}
	}()
	replies := []json.RawMessage{}
	for {
		m, e := read()
		if errors.Is(e, io.EOF) {
			return nil
		}
		if e != nil {
			return e
		}
		if m.Method == "" && len(m.ID) > 0 {
			var answer struct {
				Answers map[string]struct {
					Answers []string `json:"answers"`
				} `json:"answers"`
			}
			if json.Unmarshal(m.Result, &answer) != nil || len(answer.Answers) != 1 || len(answer.Answers["fixture_choice"].Answers) == 0 {
				return errors.New("response did not preserve typed question answer envelope")
			}
			replies = append(replies, append(json.RawMessage(nil), m.ID...))
			if e = send(map[string]any{"method": "serverRequest/resolved", "params": map[string]any{"threadId": "question-thread", "requestId": m.ID}}); e != nil {
				return e
			}
			continue
		}
		switch m.Method {
		case "fixture/ask":
			for _, id := range []json.RawMessage{json.RawMessage(`0`), json.RawMessage(`"0"`)} {
				if e = send(map[string]any{"id": id, "method": "item/tool/requestUserInput", "params": map[string]any{"threadId": "question-thread", "turnId": "question-turn", "itemId": "question-item", "isBlocking": true, "questions": []any{map[string]any{"id": "fixture_choice", "header": "Choice", "question": "Choose a fixture value", "isOther": true, "isSecret": true, "options": []any{map[string]any{"label": "Alpha", "description": "Fixture Alpha"}, map[string]any{"label": "Beta", "description": "Fixture Beta"}}}}}}); e != nil {
					return e
				}
			}
			if e = send(map[string]any{"id": m.ID, "result": map[string]any{}}); e != nil {
				return e
			}
		case "fixture/summary", "config/read":
			if e = send(map[string]any{"id": m.ID, "result": map[string]any{"experimental": enabled, "response_ids": replies}}); e != nil {
				return e
			}
		default:
			return errors.New("unexpected native question peer method")
		}
	}
}
func nativeQuestionOptions(t *testing.T, experimental bool) Options {
	t.Helper()
	o := testOptions(t, "")
	o.Args = []string{"-test.run=^TestNativeQuestionWriterPeer$"}
	o.MaxFrameBytes = 4096
	o.Env = append(o.Env, "OTTO_NATIVE_QUESTION_WRITER_HELPER=1", "OTTO_NATIVE_QUESTION_WRITER_RESOLVE="+filepath.Join(o.Dir, "resolve"))
	if experimental {
		field := reflect.ValueOf(&o).Elem().FieldByName("ExperimentalAPI")
		if !field.IsValid() || !field.CanSet() || field.Kind() != reflect.Bool {
			t.Fatal("real initialize has no explicit experimental API capability option")
		}
		field.SetBool(true)
	}
	return o
}
func openNativeQuestionClient(t *testing.T, experimental bool) (*Client, Options) {
	t.Helper()
	o := nativeQuestionOptions(t, experimental)
	c, e := Open(context.Background(), o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = c.Close(); assertPeerReaped(t, o) })
	return c, o
}
func nativeQuestionMessages(t *testing.T, c *Client) (Message, Message) {
	t.Helper()
	if e := c.Call(callContext(t), "fixture/ask", map[string]any{}, nil); e != nil {
		t.Fatal(e)
	}
	return nextMessage(t, c), nextMessage(t, c)
}
func nativeQuestionAnswer() any {
	return map[string]any{"answers": map[string]any{"fixture_choice": map[string]any{"answers": []string{"answer-canary-never-persist"}}}}
}
func nativeQuestionSummary(t *testing.T, c *Client) (bool, []json.RawMessage) {
	t.Helper()
	var s struct {
		Experimental bool              `json:"experimental"`
		IDs          []json.RawMessage `json:"response_ids"`
	}
	if e := c.Call(callContext(t), "fixture/summary", map[string]any{}, &s); e != nil {
		t.Fatal(e)
	}
	return s.Experimental, s.IDs
}

func TestNativeQuestionInitializeCapabilityIsExplicitAndDefaultsOff(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprint(enabled), func(t *testing.T) {
			c, _ := openNativeQuestionClient(t, enabled)
			got, _ := nativeQuestionSummary(t, c)
			if got != enabled {
				t.Fatal("actual initialize frame did not match selected experimental capability", got, enabled)
			}
		})
	}
}
func TestNativeQuestionRespondCheckedPreservesZeroNumericAndStringIDs(t *testing.T) {
	c, _ := openNativeQuestionClient(t, false)
	r := requireCheckedNativeResponder(t, c)
	number, text := nativeQuestionMessages(t, c)
	if string(number.ID) != `0` || string(text.ID) != `"0"` {
		t.Fatal("native request identity/type changed", string(number.ID), string(text.ID))
	}
	for _, request := range []Message{number, text} {
		if e := r.RespondChecked(callContext(t), request.ID, nativeQuestionAnswer(), func(context.Context) (func(), error) { return func() {}, nil }); e != nil {
			t.Fatal(e)
		}
		resolved := nextMessage(t, c)
		if resolved.Method != "serverRequest/resolved" {
			t.Fatal("actual native resolution absent", resolved.Method)
		}
	}
	_, ids := nativeQuestionSummary(t, c)
	if len(ids) != 2 || string(ids[0]) != `0` || string(ids[1]) != `"0"` {
		t.Fatal("actual peer received wrong exact response IDs", ids)
	}
	if e := r.RespondChecked(callContext(t), number.ID, nativeQuestionAnswer(), func(context.Context) (func(), error) {
		t.Fatal("duplicate response reached authority writer")
		return nil, nil
	}); !errors.Is(e, ErrUnknownRequest) {
		t.Fatal("duplicate answer was not rejected", e)
	}
}
func TestNativeQuestionResponseDeniedAtWriterWritesZeroAndCanBeAuthorizedLater(t *testing.T) {
	c, _ := openNativeQuestionClient(t, false)
	r := requireCheckedNativeResponder(t, c)
	request, _ := nativeQuestionMessages(t, c)
	denied := errors.New("human decision rights revoked")
	e := r.RespondChecked(callContext(t), request.ID, nativeQuestionAnswer(), func(context.Context) (func(), error) { return nil, denied })
	if !errors.Is(e, denied) {
		t.Fatal("writer denial lost cause", e)
	}
	_, ids := nativeQuestionSummary(t, c)
	if len(ids) != 0 {
		t.Fatal("denied human answer reached actual peer", ids)
	}
	if e = r.RespondChecked(callContext(t), request.ID, nativeQuestionAnswer(), func(context.Context) (func(), error) { return func() {}, nil }); e != nil {
		t.Fatal("prewrite denial consumed request instead of allowing explicit authorized retry", e)
	}
	_ = nextMessage(t, c)
	_, ids = nativeQuestionSummary(t, c)
	if len(ids) != 1 {
		t.Fatal("explicit authorized answer was lost or duplicated", ids)
	}
}
func TestNativeQuestionResolvedWhileQueuedNeverWritesStaleAnswer(t *testing.T) {
	c, o := openNativeQuestionClient(t, false)
	r := requireCheckedNativeResponder(t, c)
	request, _ := nativeQuestionMessages(t, c)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	first := make(chan error, 1)
	go func() {
		first <- c.CallChecked(context.Background(), "config/read", map[string]any{}, nil, func(ctx context.Context) (func(), error) {
			close(entered)
			select {
			case <-release:
				return func() {}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		})
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("real single writer did not enter blocking fixture lease")
	}
	answer := make(chan error, 1)
	go func() {
		answer <- r.RespondChecked(context.Background(), request.ID, nativeQuestionAnswer(), func(context.Context) (func(), error) { return func() {}, nil })
	}()
	queued := time.NewTimer(time.Second)
	defer queued.Stop()
	poll := time.NewTicker(time.Millisecond)
	defer poll.Stop()
	for len(c.writes) == 0 {
		select {
		case <-poll.C:
		case <-queued.C:
			t.Fatal("answer never entered the actual blocked writer queue")
		}
	}
	if e := os.WriteFile(filepath.Join(o.Dir, "resolve"), []byte("resolve actual pending request"), 0600); e != nil {
		t.Fatal(e)
	}
	resolved := nextMessage(t, c)
	if resolved.Method != "serverRequest/resolved" {
		t.Fatal("actual native resolution not observed before writer release")
	}
	unblock()
	if e := <-first; e != nil {
		t.Fatal(e)
	}
	select {
	case e := <-answer:
		if !errors.Is(e, ErrUnknownRequest) {
			t.Fatal("resolved queued request was still answered", e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stale queued answer did not settle")
	}
	_, ids := nativeQuestionSummary(t, c)
	if len(ids) != 0 {
		t.Fatal("resolved request answer reached real peer", ids)
	}
}
func TestNativeQuestionResponseAcquisitionCancellationIsJoinedByClose(t *testing.T) {
	c, o := openNativeQuestionClient(t, false)
	r := requireCheckedNativeResponder(t, c)
	request, _ := nativeQuestionMessages(t, c)
	entered := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- r.RespondChecked(context.Background(), request.ID, nativeQuestionAnswer(), func(ctx context.Context) (func(), error) { close(entered); <-ctx.Done(); return nil, ctx.Err() })
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("response bypassed real authority writer")
	}
	if e := c.Close(); e != nil {
		t.Fatal(e)
	}
	select {
	case e := <-done:
		if e == nil {
			t.Fatal("closed response reported success")
		}
	case <-time.After(time.Second):
		t.Fatal("Close did not join canceled response authority")
	}
	assertPeerReaped(t, o)
}
