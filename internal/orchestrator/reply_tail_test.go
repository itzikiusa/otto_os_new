package orchestrator

import (
	"os"
	"otto/internal/transcript"
	"path/filepath"
	"testing"
)

const finalOne = `{"message":{"role":"assistant","content":[{"type":"text","text":" first "}],"stop_reason":"end_turn"}}`
const finalTwo = `{"message":{"role":"assistant","content":[{"type":"text","text":"final λ"}],"stop_reason":"end_turn"}}`
const apiErr = `{"isApiErrorMessage":true,"message":{"role":"assistant","content":[{"type":"text","text":"model not found"}]}}`

func optional(t *testing.T, got, want *string) {
	t.Helper()
	if got == nil && want == nil {
		return
	}
	if got == nil || want == nil || *got != *want {
		t.Fatalf("got %v want %v", got, want)
	}
}
func TestSourceReplyEverySplit(t *testing.T) {
	body := finalOne + "\n" + `{"isSidechain":true,"message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"child"}]}}` + "\n" + apiErr + "\n" + finalTwo + "\n" + `{"broken":`
	for _, step := range []int{1, 3, 7, 64, 1000} {
		var tail ReplyTail
		for off := 0; off < len(body); {
			end := min(off+step, len(body))
			tail.Feed([]byte(body[off:end]))
			off = end
			view := transcript.ScanClaude(body[:end])
			optional(t, tail.Reply(), view.LastTurnText)
			optional(t, tail.APIError(), view.APIError)
		}
		if got := tail.Reply(); got == nil || *got != "final λ" {
			t.Fatal(got)
		}
	}
}
func TestSourceReplyStrictPartialLossyComplete(t *testing.T) {
	raw := []byte(`{"message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"`)
	raw = append(raw, 0xff)
	raw = append(raw, []byte(`"}]}}`)...)
	var tail ReplyTail
	tail.Feed(raw)
	if tail.Reply() != nil {
		t.Fatal("invalid UTF8 partial completed")
	}
	tail.Feed([]byte{'\n'})
	if got := tail.Reply(); got == nil || *got != "�" {
		t.Fatal(got)
	}
}
func TestSourceReplyPollShrinkAndSourceInodeQuirk(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sid.jsonl")
	var tail ReplyTail
	if _, err := tail.Poll(path); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(finalOne), 0600); err != nil {
		t.Fatal(err)
	}
	if n, err := tail.Poll(path); err != nil || n != uint64(len(finalOne)) {
		t.Fatal(n, err)
	}
	if n, err := tail.Poll(path); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	replacement := filepath.Join(filepath.Dir(path), "replacement")
	same := []byte(finalOne)
	for i := range same {
		if same[i] == 'f' {
			same[i] = 'x'
			break
		}
	}
	if err := os.WriteFile(replacement, same, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	if n, err := tail.Poll(path); err != nil || n != 0 {
		t.Fatalf("source must not reset same-size replacement: %d %v", n, err)
	}
	shorter := `{"message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"x"}]}}`
	if err := os.WriteFile(path, []byte(shorter), 0600); err != nil {
		t.Fatal(err)
	}
	if n, err := tail.Poll(path); err != nil || n != uint64(len(shorter)) {
		t.Fatal(n, err)
	}
	if got := tail.Reply(); got == nil || *got != "x" {
		t.Fatal(got)
	}
}

// Direct translation of claude_pty.rs:758's file-append matrix, including all
// native shapes and cursor assertions; Feed-only coverage above is additional.
func TestSourceReplyEveryFileSplit(t *testing.T) {
	body := `{"type":"summary","summary":"meta"}` + "\n\n" +
		`{"message":{"role":"user","content":"plan é this"}}` + "\n" +
		`{"isSidechain":true,"message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"child"}]}}` + "\n" +
		`{"message":{"role":"assistant","stop_reason":"tool_use","content":[{"type":"text","text":"working"}]}}` + "\n" +
		`{"message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"first ✓"},{"type":"text","text":"second"}]}}` + "\nnot json at all\n" +
		`{"isApiErrorMessage":true,"message":{"role":"assistant","stop_reason":"stop_sequence","content":[{"type":"text","text":" model not found "}]}}` + "\n" +
		`{"isApiErrorMessage":true,"message":{"role":"assistant","content":[{"type":"text","text":"later error"}]}}` + "\n" + finalTwo
	for _, step := range []int{1, 3, 7, 64, 1000} {
		path := filepath.Join(t.TempDir(), "s.jsonl")
		if e := os.WriteFile(path, nil, 0600); e != nil {
			t.Fatal(e)
		}
		var tail ReplyTail
		for off := 0; off < len(body); {
			end := min(off+step, len(body))
			f, e := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600)
			if e != nil {
				t.Fatal(e)
			}
			_, e = f.WriteString(body[off:end])
			_ = f.Close()
			if e != nil {
				t.Fatal(e)
			}
			n, e := tail.Poll(path)
			sourceAssert(t, "claude_pty.rs:797", e == nil && n == uint64(end-off))
			if e != nil || n != uint64(end-off) {
				t.Fatal(n, e, end-off)
			}
			off = end
			whole := transcript.LossyUTF8([]byte(body[:end]))
			sourceAssert(t, "claude_pty.rs:802", sameOptional(tail.Reply(), CompletedTurnText(whole)))
			optional(t, tail.Reply(), CompletedTurnText(whole))
			sourceAssert(t, "claude_pty.rs:807", sameOptional(tail.APIError(), TranscriptAPIError(whole)))
			optional(t, tail.APIError(), TranscriptAPIError(whole))
		}
		sourceAssert(t, "claude_pty.rs:813", sameOptional(tail.Reply(), strptr("final λ")))
		optional(t, tail.Reply(), strptr("final λ"))
		sourceAssert(t, "claude_pty.rs:814", sameOptional(tail.APIError(), strptr("model not found")))
		optional(t, tail.APIError(), strptr("model not found"))
		n, e := tail.Poll(path)
		sourceAssert(t, "claude_pty.rs:815", e == nil && n == 0)
		if e != nil || n != 0 {
			t.Fatal(n, e)
		}
		replacement := `{"message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"new"}]}}` + "\n"
		if e := os.WriteFile(path, []byte(replacement), 0600); e != nil {
			t.Fatal(e)
		}
		if _, e := tail.Poll(path); e != nil {
			t.Fatal(e)
		}
		sourceAssert(t, "claude_pty.rs:819", sameOptional(tail.Reply(), strptr("new")))
		optional(t, tail.Reply(), strptr("new"))
		sourceAssert(t, "claude_pty.rs:820", tail.APIError() == nil)
		optional(t, tail.APIError(), nil)
	}
	var empty ReplyTail
	_, e := empty.Poll(filepath.Join(t.TempDir(), "missing.jsonl"))
	sourceAssert(t, "claude_pty.rs:823", os.IsNotExist(e))
	if !os.IsNotExist(e) {
		t.Fatal(e)
	}
}
