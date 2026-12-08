package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"otto/internal/transcript"
	"sync"
	"time"
)

type SummarizerAttempt struct {
	dir      string
	Provider string
	Meta     *orderedjson.Object
	once     sync.Once
	closeErr error
}

func NewSummarizerAttempt(base, provider, model string) (*SummarizerAttempt, error) {
	dir, e := os.MkdirTemp(base, "otto-summary-")
	if e != nil {
		return nil, e
	}
	provider = trim(provider)
	if provider == "" {
		provider = "claude"
	}
	meta := orderedjson.New()
	meta.Set("source", "review_summarizer")
	meta.Set("read_only", true)
	meta.Set("project_settings", false)
	if model = trim(model); model != "" {
		meta.Set("model", model)
	}
	return &SummarizerAttempt{dir: dir, Provider: provider, Meta: meta}, nil
}
func (a *SummarizerAttempt) ResultPath() string { return transcript.JoinPath(a.dir, "result.json") }
func (a *SummarizerAttempt) TemporaryPath() string {
	return transcript.JoinPath(a.dir, "result.json.tmp")
}
func (a *SummarizerAttempt) Close() error {
	a.once.Do(func() { a.closeErr = os.RemoveAll(a.dir) })
	return a.closeErr
}
func (a *SummarizerAttempt) Prompt(prompt string) string {
	return prompt + "\n\nReturn the final draft comments as a JSON array. Each item must include a string body. Write the COMPLETE JSON array to the temporary file " + a.TemporaryPath() + " first, then atomically rename it to " + a.ResultPath() + ". Do not write directly to the final file or publish it before all comments are complete. The final file is the completion signal; a chat reply alone does not complete this task."
}
func ValidSummaryResult(text string) bool {
	raw := []byte(text)
	_, n, e := serdejson.DecodeFieldPrefix(raw, serdejson.Field{Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &draftSchema}})
	if e != nil || trim(string(raw[n:])) != "" {
		return false
	}
	var rows []DraftComment
	return json.Unmarshal(raw, &rows) == nil
}

type SummarizerTurn func(context.Context, func(string)) (string, error)

// DriveSummarizer ports the source ready/publication/turn/deadline protocol.
// Production supplies the actual shared managed agent runner, not a mock manager.
// A Go worker is joined before its scratch owner can unlink files: unlike a Rust
// future it cannot be dropped to stop polling synchronous accepted startup.
func DriveSummarizer(ctx context.Context, budget time.Duration, turn SummarizerTurn, publish func(context.Context, string) error, stop func(context.Context, string)) (string, error) {
	if ctx.Err() != nil {
		return "", errors.New("review cancelled")
	}
	workCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	ready := make(chan string, 1)
	type completion struct {
		text string
		err  error
	}
	completed := make(chan completion, 1)
	var readyOnce sync.Once
	go func() {
		result := completion{}
		defer func() {
			if p := recover(); p != nil {
				result.err = fmt.Errorf("summarizer turn panicked: %v", p)
			}
			completed <- result
		}()
		result.text, result.err = turn(workCtx, func(id string) { readyOnce.Do(func() { ready <- id }) })
	}()
	timer := time.NewTimer(budget)
	defer timer.Stop()
	var id *string
	var result completion
	finished := false
	publication := func(s string) error { id = &s; return publish(workCtx, s) }
loop:
	for {
		if ctx.Err() != nil {
			result.err = errors.New("review cancelled")
			break
		}
		select {
		case s := <-ready:
			if e := publication(s); e != nil {
				result.err = e
				break loop
			}
		case result = <-completed:
			finished = true
			if id == nil {
				select {
				case s := <-ready:
					if e := publication(s); e != nil {
						result.err = e
					}
				default:
				}
			}
			break loop
		case <-ctx.Done():
			result.err = errors.New("review cancelled")
			break loop
		case <-timer.C:
			result.err = errors.New("summarizer absolute deadline exceeded")
			break loop
		}
	}
	cancel()
	if !finished {
		<-completed
	}
	if id == nil {
		select {
		case s := <-ready:
			id = &s
		default:
		}
	}
	if id != nil {
		stop(context.WithoutCancel(ctx), *id)
	}
	return result.text, result.err
}
