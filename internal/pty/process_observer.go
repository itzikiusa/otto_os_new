package pty

// RequireChildObserver checks the existing nonreaping child observer boundary.
// A caller owns the child and its sole eventual Wait. CGO-disabled builds
// refuse this operation rather than emulate observation by reaping the PID.
func RequireChildObserver() error { return runtimeSupported() }

// ObserveChildExitUnreaped waits for an owned child's exit without releasing
// its PID. The caller must perform any final process-group signals BEFORE its
// sole Wait, and must not concurrently reap the child through another path.
func ObserveChildExitUnreaped(pid int) error { return waitUnreaped(pid) }
