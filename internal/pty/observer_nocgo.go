//go:build (darwin || linux) && !cgo

package pty

func runtimeSupported() error { return ErrUnsupportedRuntime }
func waitUnreaped(int) error  { return ErrUnsupportedRuntime }

func accountShell() string { return "/bin/sh" }
