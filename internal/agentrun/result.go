// Package agentrun owns managed agent turn completion and recovery primitives.
package agentrun

import (
	"encoding/json"
	"os"
	"otto/internal/serdejson"
	"strings"
	"time"
)

type FailReason string

const (
	Stuck        FailReason = "stuck"
	Timeout      FailReason = "timeout"
	Exited       FailReason = "exited"
	SessionGone  FailReason = "session-gone"
	CreateFailed FailReason = "create-failed"
	Stopped      FailReason = "stopped"
	Superseded   FailReason = "superseded"
)

type RunOutcome struct {
	Raw       *string
	SessionID *string
	Reason    FailReason
}

func (r RunOutcome) Errored() bool                   { return r.Reason != "" }
func RetireAfterFinalFailure(reason FailReason) bool { return reason == Stopped }
func DeadlineFires(idle, waiting time.Duration, outExists bool) bool {
	return !outExists && idle >= waiting
}
func StuckFires(idle, stuck time.Duration, outExists bool) bool { return !outExists && idle >= stuck }

// ResultTextValid retains the source's lenient first-eight-opener rule while
// applying the shared strict serde JSON validator to each decoded value.
func ResultTextValid(text string, valid func(string) bool) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	if valid != nil {
		return valid(text)
	}
	candidates := 0
	for i, r := range text {
		if r != '{' && r != '[' {
			continue
		}
		candidates++
		if candidates > 8 {
			break
		}
		var raw json.RawMessage
		if json.NewDecoder(strings.NewReader(text[i:])).Decode(&raw) != nil {
			continue
		}
		if _, e := serdejson.ParseValue(raw); e == nil {
			return true
		}
	}
	return false
}

// TakeResultFile consumes only validated UTF-8 results. Invalid/partial files
// remain the producer's destination; a failed unlink does not discard its value.
func TakeResultFile(path string, valid func(string) bool) (string, bool) {
	bytes, e := os.ReadFile(path)
	if e != nil {
		return "", false
	}
	text := string(bytes)
	if !validUTF8(bytes) || !ResultTextValid(text, valid) {
		return "", false
	}
	_ = os.Remove(path)
	return text, true
}
