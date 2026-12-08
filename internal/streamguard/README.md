# Live stream authorization

Source: `crates/otto-connections/src/stream_guard.rs`.

`GuardBody(ctx, body, authorized)` requires an actual body and authorization
callback; it never supplies an allow default. The caller reloads the current
user, feature grant and resource policy inside that callback. A denial produces
normal EOF before additional data. Checks occur before the first body read and
at one-second intervals while idle. Successful completion time is recorded,
matching the source throttle. Underlying body errors are preserved.

The callback must honor its context and body.Close must interrupt pending reads
(as HTTP bodies and process pipes do). Close cancels and joins outstanding work.
Private fixtures verify source interval boundaries, a backward clock, initial
denial without body reads, allowed data, idle revocation, pending-check cancel
and source body-error propagation. Observed compile RED preceded implementation;
latest bounded race verification passed in 2.235 seconds. No daemon routes or
consumer authorization policies are implied by this leaf.
