//go:build darwin && cgo && otto_desktop_probe && otto_desktop_roles_probe && otto_desktop_bar_probe && otto_desktop_snips_probe && otto_desktop_browser_probe && otto_desktop_telemetry_probe

package app

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks -DOTTO_DESKTOP_TELEMETRY_PROBE
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include <stdlib.h>
void otto_desktop_telemetry_complete(const char *report);
*/
import "C"

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"otto/internal/desktop/nativebridge"
	"otto/internal/hostreceipt"
	"otto/internal/processidentity"
	"otto/internal/telemetrycollector"
	"sync"
	"time"
	"unsafe"
)

type nativeTelemetryCheck struct {
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
}
type nativeTelemetryReport struct {
	Checks      []nativeTelemetryCheck                      `json:"checks"`
	Observation *telemetrycollector.NativeCohortObservation `json:"observation,omitempty"`
	Error       string                                      `json:"error,omitempty"`
}

var nativeTelemetryObservation struct {
	sync.Mutex
	lifecycle    *TelemetryLifecycle
	host         *nativebridge.Host
	startErr     error
	receipt      *hostreceipt.Receipt
	registration *telemetrycollector.DesktopRegistration
	inspector    *processidentity.Inspector
	completed    bool
}

func observeNativeTelemetryStart(l *TelemetryLifecycle, h *nativebridge.Host, err error) {
	nativeTelemetryObservation.Lock()
	defer nativeTelemetryObservation.Unlock()
	nativeTelemetryObservation.lifecycle = l
	nativeTelemetryObservation.host = h
	nativeTelemetryObservation.startErr = err
}
func sameObservedProcess(a, b processidentity.Basic) bool {
	return a.PID != 0 && a.PID == b.PID && a.Birth == b.Birth && !a.Zombie && !b.Zombie && a.RealUID != nil && b.RealUID != nil && *a.RealUID == *b.RealUID && a.Executable != nil && b.Executable != nil && *a.Executable == *b.Executable
}

//export ottoDesktopTelemetryBegin
func ottoDesktopTelemetryBegin() {
	go func() {
		report := nativeTelemetryReport{}
		check := func(name string, passed bool) bool {
			report.Checks = append(report.Checks, nativeTelemetryCheck{name, passed})
			return passed
		}
		defer func() {
			raw, _ := json.Marshal(report)
			fmt.Fprintln(os.Stderr, "actual native telemetry evidence:", string(raw))
			value := C.CString(string(raw))
			defer C.free(unsafe.Pointer(value))
			C.otto_desktop_telemetry_complete(value)
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		nativeTelemetryObservation.Lock()
		l, h, startErr := nativeTelemetryObservation.lifecycle, nativeTelemetryObservation.host, nativeTelemetryObservation.startErr
		nativeTelemetryObservation.Unlock()
		if !check("actual-telemetry-bootstrap-registration-start-succeeded", l != nil && h != nil && startErr == nil) {
			report.Error = fmt.Sprint(startErr)
			return
		}
		l.mu.Lock()
		inspector, registration, started, closed := l.inspector, l.registration, l.started, l.closed
		l.mu.Unlock()
		reg, ok := registration.(*telemetrycollector.DesktopRegistration)
		if !check("actual-telemetry-accepted-concrete-registration-and-shared-inspector", ok && reg != nil && inspector != nil && started && !closed) {
			return
		}
		receipt, err := h.CaptureTelemetryHost(ctx, inspector, nativebridge.TelemetryDevelopment)
		if !check("actual-telemetry-capture-validates-live-Wails-main-attachment", err == nil && receipt != nil) {
			report.Error = fmt.Sprint(err)
			return
		}
		identity, err := receipt.Identity(ctx, inspector)
		if !check("actual-telemetry-receipt-is-current-native-process-incarnation", err == nil && identity.PID == processidentity.PID(os.Getpid()) && receipt.Mode() == hostreceipt.Development) {
			report.Error = fmt.Sprint(err)
			return
		}
		foreign, err := processidentity.NewInspector()
		if err != nil {
			report.Error = err.Error()
			return
		}
		_, foreignErr := receipt.Identity(ctx, foreign)
		if !check("actual-telemetry-native-receipt-rejects-different-inspector", foreignErr != nil) {
			return
		}
		nativeTelemetryObservation.Lock()
		nativeTelemetryObservation.receipt = receipt
		nativeTelemetryObservation.registration = reg
		nativeTelemetryObservation.inspector = inspector
		nativeTelemetryObservation.Unlock()
		var observation telemetrycollector.NativeCohortObservation
		for {
			observation, err = reg.ObserveNativeCohort(ctx)
			if err != nil {
				report.Error = err.Error()
				check("actual-telemetry-registered-native-cohort-observation", false)
				return
			}
			last := observation
			report.Observation = &last
			found := false
			for _, child := range observation.Children {
				if child.Label == "ui-webcontent" {
					found = true
					break
				}
			}
			if found {
				break
			}
			select {
			case <-ctx.Done():
				report.Error = "no actual source-classified WebContent in owned cohort before deadline"
				check("actual-telemetry-registered-native-cohort-observation", false)
				return
			case <-time.After(time.Second):
			}
		}
		report.Observation = &observation
		if !check("actual-telemetry-registered-native-cohort-observation", true) {
			return
		}
		if !check("actual-telemetry-accepted-registration-matches-live-native-receipt", observation.Inspector == inspector && sameObservedProcess(observation.Host.Identity, identity) && observation.Coalition != 0) {
			return
		}
		if !check("actual-telemetry-host-raw-native-resource-snapshot", observation.Host.Process.Present && observation.Host.Process.ResidentBytes > 0) {
			return
		}
		webcontent := false
		valid := true
		seen := map[processidentity.PID]bool{identity.PID: true}
		for _, child := range observation.Children {
			pid := child.Identity.PID
			valid = valid && !seen[pid] && child.Coalition == observation.Coalition
			if child.Present {
				valid = valid && sameObservedProcess(child.Snapshot.Identity, child.Identity)
			}
			seen[pid] = true
			if child.Label == "ui-webcontent" && child.Present && child.Snapshot.Process.Present && child.Snapshot.Process.ResidentBytes > 0 {
				webcontent = true
			}
		}
		if !check("actual-telemetry-real-WebContent-cohort-and-raw-resource-attribution", webcontent && valid) {
			return
		}
		select {
		case <-receipt.Done():
			check("actual-telemetry-receipt-live-through-resource-observation", false)
			return
		default:
			check("actual-telemetry-receipt-live-through-resource-observation", true)
		}
		nativeTelemetryObservation.Lock()
		nativeTelemetryObservation.completed = true
		nativeTelemetryObservation.Unlock()
	}()
}
func observeNativeTelemetryAfterRun() {
	nativeTelemetryObservation.Lock()
	l, h, receipt, reg, inspector, completed := nativeTelemetryObservation.lifecycle, nativeTelemetryObservation.host, nativeTelemetryObservation.receipt, nativeTelemetryObservation.registration, nativeTelemetryObservation.inspector, nativeTelemetryObservation.completed
	nativeTelemetryObservation.Unlock()
	check := func(name string, passed bool) {
		if passed {
			fmt.Println("PASS", name)
		} else {
			fmt.Println("FAIL", name)
			observationFailures.Add(1)
		}
	}
	check("actual-telemetry-native-probe-completed-before-shutdown", completed)
	check("actual-telemetry-lifecycle-and-registration-joined", l != nil && l.ShutdownComplete() && reg != nil && reg.ShutdownComplete())
	if receipt == nil || inspector == nil || h == nil {
		check("actual-telemetry-shutdown-revokes-native-receipt-and-capture", false)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, receiptErr := receipt.Identity(ctx, inspector)
	_, captureErr := h.CaptureTelemetryHost(ctx, inspector, nativebridge.TelemetryDevelopment)
	revoked := false
	select {
	case <-receipt.Done():
		revoked = true
	default:
	}
	check("actual-telemetry-shutdown-revokes-native-receipt-and-capture", revoked && receiptErr != nil && captureErr != nil)
}
