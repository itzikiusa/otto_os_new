package agentrun

// Blocking performs actual filesystem/fold work on an owned scheduler task and
// joins it before returning. A panic is re-raised in the caller, matching the
// source offload helper; no canceled/disconnected caller leaves a detached job.
func Blocking[T any](work func() T) T {
	type result struct {
		value    T
		panicked bool
		payload  any
	}
	done := make(chan result, 1)
	go func() {
		r := result{panicked: true}
		defer func() {
			if r.panicked {
				r.payload = recover()
			}
			done <- r
		}()
		r.value = work()
		r.panicked = false
	}()
	r := <-done
	if r.panicked {
		panic(r.payload)
	}
	return r.value
}
