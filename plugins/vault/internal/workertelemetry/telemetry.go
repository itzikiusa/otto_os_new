// Package workertelemetry measures work on Otto's private protocol.
package workertelemetry

import (
	"bytes"
	"encoding/json"
	"io"
	"time"
)

const maxMetadataBytes = 128

// Outcome is a bounded operation result. It carries no error text.
type Outcome string

const (
	OutcomeOK    Outcome = "ok"
	OutcomeError Outcome = "error"
)

// Measurement is the only information a worker reports for local diagnostics.
type Measurement struct {
	DurationNS uint64  `json:"duration_ns"`
	Outcome    Outcome `json:"outcome"`
}

// Invocation times one sampled request. Its zero value is inactive.
type Invocation struct {
	started time.Time
}

// Start starts a monotonic measurement only for valid sampled host metadata.
func Start(metadata json.RawMessage) Invocation {
	if len(metadata) == 0 || len(metadata) > maxMetadataBytes || !sampledMetadata(metadata) {
		return Invocation{}
	}
	return Invocation{started: time.Now()}
}

// StartTraceparent handles fixed-width binary frames with no JSON metadata.
func StartTraceparent(traceparent string) Invocation {
	if !sampledTraceparent(traceparent) {
		return Invocation{}
	}
	return Invocation{started: time.Now()}
}

// Finish returns an optional measurement ready for the worker response envelope.
func (i Invocation) Finish(ok bool) *Measurement {
	if i.started.IsZero() {
		return nil
	}
	outcome := OutcomeError
	if ok {
		outcome = OutcomeOK
	}
	// A fast operation can complete within one monotonic clock tick.
	return &Measurement{DurationNS: uint64(max(time.Nanosecond, time.Since(i.started))), Outcome: outcome}
}

func sampledMetadata(raw []byte) bool {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return false
	}
	if token, err := decoder.Token(); err != nil || token != "traceparent" {
		return false
	}
	token, err := decoder.Token()
	traceparent, ok := token.(string)
	if err != nil || !ok || !sampledTraceparent(traceparent) {
		return false
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim('}') {
		return false
	}
	_, err = decoder.Token()
	return err == io.EOF
}

func sampledTraceparent(value string) bool {
	return len(value) == 55 && value[:3] == "00-" && value[35] == '-' && value[52:] == "-01" &&
		nonzeroLowerHex(value[3:35]) && nonzeroLowerHex(value[36:52])
}

func nonzeroLowerHex(value string) bool {
	nonzero := false
	for index := 0; index < len(value); index++ {
		digit := value[index]
		if (digit < '0' || digit > '9') && (digit < 'a' || digit > 'f') {
			return false
		}
		nonzero = nonzero || digit != '0'
	}
	return nonzero
}
