package app

import (
	"otto/internal/desktop/panicguard"
	"otto/internal/desktop/tray"
)

// This is the actual callback handed to the native tray provider. Recover at
// the callback boundary, on the goroutine invoking the handler, just as the
// source on_menu_event/run-event wrappers do. No other worker is recovered.
func guardNativeTrayEvents(logger *panicguard.Logger, handler func(tray.NativeEvent)) func(tray.NativeEvent) {
	return func(event tray.NativeEvent) {
		label := "run-event"
		if event.Kind == "menu" {
			label = "menu"
		}
		defer logger.Recover(label)
		handler(event)
	}
}

// The captured launch identity reaches both panic and Objective-C log output.
func newDesktopCrashLogger(path, version string) *panicguard.Logger {
	return panicguard.New(panicguard.Options{Path: path, Version: version})
}
