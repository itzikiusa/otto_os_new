package session

import (
	"context"
	"encoding/json"
	"otto/internal/pty"
	"otto/internal/serdejson"
	"otto/internal/sourcebase64"
	"time"
)

const (
	FlowAutoResume = 2 * time.Second
	ResyncInterval = 500 * time.Millisecond
	AckRate        = 400.0
	AckBurst       = 800.0
)

type recovery struct {
	lines uint64
	at    time.Time
}
type ResyncQueue struct {
	pending     *recovery
	nextAllowed *time.Time
}

func (q *ResyncQueue) Request(lines uint64, now time.Time) {
	due := now
	if q.nextAllowed != nil && q.nextAllowed.After(due) {
		due = *q.nextAllowed
	}
	if q.pending != nil {
		due = q.pending.at
	}
	q.pending = &recovery{min(lines, 10000), due}
}
func (q *ResyncQueue) Deadline() *time.Time {
	if q.pending == nil {
		return nil
	}
	at := q.pending.at
	return &at
}
func (q *ResyncQueue) TakeReady(now time.Time) (uint64, bool) {
	if q.pending == nil || now.Before(q.pending.at) {
		return 0, false
	}
	lines := q.pending.lines
	q.pending = nil
	at := now.Add(ResyncInterval)
	q.nextAllowed = &at
	return lines, true
}

type FlowGate struct{ pausedUntil *time.Time }

func (g *FlowGate) Pause(now time.Time)  { at := now.Add(FlowAutoResume); g.pausedUntil = &at }
func (g *FlowGate) Deadline() *time.Time { return copied(g.pausedUntil) }
func (g *FlowGate) Resume(output *pty.OutputSubscription) bool {
	pending := false
	if g.pausedUntil != nil {
		pending = output.Pending()
	}
	return g.resumePending(pending)
}
func (g *FlowGate) resumePending(pending bool) bool {
	paused := g.pausedUntil != nil
	g.pausedUntil = nil
	return paused && pending
}
func FlowDeadline(ctx context.Context, at *time.Time) error {
	if at == nil {
		<-ctx.Done()
		return ctx.Err()
	}
	timer := time.NewTimer(time.Until(*at))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

type TerminalFrame struct {
	Type          string
	Data          string
	GrantEpoch    uint64
	Cols, Rows    uint16
	Lines         *uint64
	Window, Bytes uint64
}

func linesField() serdejson.Field {
	return serdejson.Field{Name: "lines", Kind: serdejson.Usize, Default: true, Nullable: true}
}

var terminalFields = map[string][]serdejson.Field{
	"input": {required("data", serdejson.String), required("grant_epoch", serdejson.Uint64)}, "resize": {required("cols", serdejson.Uint16), required("rows", serdejson.Uint16), required("grant_epoch", serdejson.Uint64)}, "scrollback": {linesField()}, "snapshot": {}, "resync": {linesField()}, "pause": {}, "resume": {}, "credit": {{Name: "window", Kind: serdejson.Uint64, Default: true}}, "ack": {required("bytes", serdejson.Uint64)},
}

func DecodeTerminalFrame(raw []byte) (TerminalFrame, error) {
	kind, fields, err := taggedFields(raw, "Frame", []string{"input", "resize", "scrollback", "snapshot", "resync", "pause", "resume", "credit", "ack"}, terminalFields)
	if err != nil {
		return TerminalFrame{}, err
	}
	f := TerminalFrame{Type: kind}
	for _, entry := range []struct {
		name  string
		value any
	}{{"data", &f.Data}, {"grant_epoch", &f.GrantEpoch}, {"cols", &f.Cols}, {"rows", &f.Rows}, {"lines", &f.Lines}, {"window", &f.Window}, {"bytes", &f.Bytes}} {
		if raw, ok := fields[entry.name]; ok {
			if err := json.Unmarshal(raw, entry.value); err != nil {
				return TerminalFrame{}, err
			}
		}
	}
	return f, nil
}
func (f *TerminalFrame) UnmarshalJSON(raw []byte) error {
	value, err := DecodeTerminalFrame(raw)
	if err == nil {
		*f = value
	}
	return err
}
func DecodeInput(data string) ([]byte, error) {
	body, err := sourcebase64.DecodeStandard(data)
	if err != nil {
		return nil, invalid("Input must use base64 encoding")
	}
	if len(body) > 32768 {
		return nil, invalid("Input exceeds 32 KiB")
	}
	return body, nil
}
