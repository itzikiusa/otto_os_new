package nativebridge

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/desktop/bridge"
	"otto/internal/processidentity"
	"testing"
)

type telemetryCaptureDriver struct {
	calls int
	facts nativeTelemetryFacts
}

func (d *telemetryCaptureDriver) attach(bridge.EventTarget, string, string, NativeView) error {
	return nil
}
func (d *telemetryCaptureDriver) respond(bridge.EventTarget, Response) {}
func (d *telemetryCaptureDriver) deliver(context.Context, bridge.EventTarget, string, json.RawMessage) error {
	return nil
}
func (d *telemetryCaptureDriver) detach(bridge.EventTarget)   {}
func (d *telemetryCaptureDriver) close(context.Context) error { return nil }
func (d *telemetryCaptureDriver) captureTelemetry(ctx context.Context, target bridge.EventTarget) (nativeTelemetryFacts, error) {
	d.calls++
	return d.facts, ctx.Err()
}
func TestTelemetryReceiptRequiresActualHostAndInspector(t *testing.T) {
	ctx := context.Background()
	inspector, e := processidentity.NewInspector()
	if e != nil {
		t.Fatal(e)
	}
	d := &telemetryCaptureDriver{}
	h := newHost(bridge.Services{}, d)
	if _, e = h.CaptureTelemetryHost(ctx, inspector, TelemetryDevelopment); e == nil {
		t.Fatal("unbound host accepted")
	}
	if d.calls != 0 {
		t.Fatal("unbound host reached native adapter")
	}
	if _, e = h.register(1, "main", "wails://wails"); e != nil {
		t.Fatal(e)
	}
	if _, e = h.CaptureTelemetryHost(ctx, nil, TelemetryDevelopment); e == nil {
		t.Fatal("nil inspector accepted")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, e = h.CaptureTelemetryHost(canceled, inspector, TelemetryDevelopment); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	receipt, e := h.CaptureTelemetryHost(ctx, inspector, TelemetryDevelopment)
	if e != nil {
		t.Fatal(e)
	}
	if receipt.Mode() != TelemetryDevelopment {
		t.Fatal("development receipt mislabeled installed")
	}
	id, e := receipt.Identity(ctx, inspector)
	if e != nil || id.PID == 0 || id.RealUID == nil || id.Executable == nil {
		t.Fatal(id, e)
	}
	other, e := processidentity.NewInspector()
	if e != nil {
		t.Fatal(e)
	}
	if _, e = receipt.Identity(ctx, other); e == nil {
		t.Fatal("different inspector accepted")
	}
	copyID := id
	*copyID.Executable = "changed"
	if again, e := receipt.Identity(ctx, inspector); e != nil || *again.Executable == "changed" {
		t.Fatal("receipt identity exposed mutable state", e)
	}
	if _, e = h.CaptureTelemetryHost(ctx, inspector, TelemetryInstalled); e == nil {
		t.Fatal("unbundled native facts certified installed")
	}
	if e = h.Close(ctx); e != nil {
		t.Fatal(e)
	}
	if _, e = receipt.Identity(ctx, inspector); e == nil {
		t.Fatal("closed host receipt remained live")
	}
}
func TestTelemetryReceiptCannotBeForgedByJSON(t *testing.T) {
	var r TelemetryHostReceipt
	if e := json.Unmarshal([]byte(`{"PID":1,"BundlePath":"/Applications/Otto.app","mode":"installed"}`), &r); e != nil {
		t.Fatal(e)
	}
	inspector, e := processidentity.NewInspector()
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.Identity(context.Background(), inspector); e == nil {
		t.Fatal("JSON forged an owned receipt")
	}
}
