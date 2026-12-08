# Native identity leaf: authored code, native verification pending

`Inspector` provides basic PID/PPID/real-UID/executable/incarnation without argv,
then candidate-only argv with before/after incarnation checks and direct-PID
signal revalidation. No all-process argv snapshot or process-name kill is exposed.
Darwin uses libproc plus candidate-only KERN_PROCARGS2; Linux uses procfs basic
metadata/exe before cmdline. Environment entries are not returned as a deliberate
separate field or logged. Unknown metadata remains unavailable, never fabricated.

Birth is opaque: Darwin retains seconds+nanoseconds; Linux retains raw kernel
start ticks without an elapsed-time approximation. Consumers compare identity,
not wall-clock age. Fractional matching is an approved safety adaptation. There
is still an inspection→signal race on systems without an incarnation-bound signal
primitive; this API does not claim atomic PID-reuse elimination.

`WaitChildUnreaped` is restricted by contract to a child actually owned by this
process. It uses WEXITED|WNOWAIT with EINTR retry, mirroring the already reviewed
PTY primitive without changing PTY files. Collector marks its child exited under
its signal mutex before its sole Cmd.Wait reaps; no later Stop signals that PID.

Tests first observed missing APIs. Injected-reader and raw-byte argv fixture
scoped race passed1.238s, with a later whole-package pass1.228s. Those tests do not
invoke native enumeration, argv reads, signals, child waiting or compiler/process
fixtures. Darwin native code compiled as part of that gate; Linux native source
still needs coordinator cross-platform build/execution. No live user process or
user-profile inspection was performed by this author. Actual lifecycle fixtures
are coordinator-only under the collector's otto_telemetry_native build tag.
