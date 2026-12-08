package adoption

import (
	"context"
	"strings"
	"testing"
)

func TestIndependentPreparedCannotOverwriteAnotherWriterJournal(t *testing.T) {
	f := fixture(t)
	p := prepare(t, f)
	stale, err := LoadPrepared(context.Background(), f.input.Destination, p.ReceiptSHA256())
	if err != nil {
		t.Fatal(err)
	}
	begin(t, p, f.input)
	if err := stale.Journal().Begin(context.Background(), f.input.Generation, f.input.Envelope.SHA256, f.input.TypedPlanSHA256, strings.Repeat("d", 64)); err == nil {
		t.Fatal("stale Prepared replaced another active frame lease")
	}
	dataReady(t, p, f.input)
	if err := stale.Journal().Abort(context.Background(), f.input.Generation, true); err == nil {
		t.Fatal("stale Prepared rolled back durable DataReady")
	}
	if status(t, p, f.input) != "data_ready" {
		t.Fatal("concurrent descriptor corrupted retained import")
	}
}
