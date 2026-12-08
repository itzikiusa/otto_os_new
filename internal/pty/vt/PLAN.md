# Faithful emulator and holder integration plan

Coordinator approved 2026-10-23. Source pin:
`1f2ef5417569cd885d4768c34f10deca770c4b6d/vendor/vt100` 0.16.2,
4358 Rust source lines, MIT (license retained beside port).

1. Establish executable Rust oracle using the pinned vendored crate, with
   isolated manifest/target and synthetic stream/resize/cap fixtures. Compare
   exact formatted byte sequences, not only text-presence assertions. Port
   the source PTY regressions for all five Otto patches.
2. Port cell/attributes/rows/grid/screen/formatters directly into Go. Reuse
   coordinator-verified stable `charmbracelet/x/ansi` v0.11.9 only as streaming
   DEC tokenizer. Preserve source per-character width, 22-byte cell capacity,
   soft-wrap markers, primary/alternate grids, margins/origin/cursor state,
   input modes and exact emitted escape sequences. Width tables must be
   validated against pinned unicode-width0.2.2 rather than assuming a Go
   library's newest Unicode table is equivalent.
3. Preserve all five source patches: top-anchored region history; full-width
   logical-line history replay; primary-grid reflow and bottom-anchored height
   changes; CSI3J saved-history erasure; compact copy-on-write history rows and
   runtime history cap. Captures share immutable retained history and copy
   mutable visible state, formatting outside the mirror lock.
4. Integrate real Mirror into existing local PTY Handle: parse and output
   publication under one mutex; capture+subscribe under that same mutex;
   raw-ring update after releasing it. Source resize behavior changes emulator
   first and rolls back after failed ioctl only if its size remains current.
   No coherent snapshot API exists before this is real and oracle validated.
5. Port real holder library/server and held connection. Wire protocol 1.2:
   frozen 5-byte frame header; 64MiB maximum payload; frozen HELLO/ACK/KILL/
   RELEASE, unknown additive frames ignored; screen/history SNAPSHOT before
   OUTPUT; INPUT sequence ACK means actual TTY completion, delivery-unknown
   is distinct from confirmed closed. Superseded clients detach without
   reconnecting or reporting false exit. Preserve source bounded reconnect,
   terminate confirmation, release/kill replay, orphan/exit-linger policy,
   private owned socket directory, short-path fallback and holder marker.
6. Exercise holder through explicitly marked test-binary re-execution with
   temporary private sockets/CWDs. Prove daemon-side detach/reconnect retains
   the same child, lag/supersession correctness, ACK ordering and cleanup.
   Strict CommandSpec/holder JSON and source account-shell normalization are
   integrated here before any external spawn wire is exposed. Coordinator
   activates the actual ottod helper only after the library is complete;
   until then main continues explicit rejection before opening state.
7. Session manager/WS activation follows through parent-owned integration,
   after actual holder and snapshot contracts pass. No production profile,
   user session, real CLI, or original daemon participates in acceptance.

Go tests/builds, dependency changes and Rust oracle execution are coordinator
owned. This document records the plan, not completed parity.
