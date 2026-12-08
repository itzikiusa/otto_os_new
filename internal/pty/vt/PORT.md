# Source emulator port evidence

Pinned source `1f2ef5417569cd885d4768c34f10deca770c4b6d/vendor/vt100`,
version 0.16.2, MIT license retained in LICENSE. This is a Go implementation of
that emulator's behavior reachable from otto-pty; it does not invoke Rust in
production. Rust appears only in the independent test oracle.

| Source | Go | Scope |
| --- | --- | --- |
| cell.rs, attrs.rs | cell.go | Fixed 22-byte content, flags, 32-byte cell layout, exact supported attributes and SGR diff formatting |
| row.rs | row.go | Mutable cells, wide-pair edits, logical wrap, trimmed immutable history, plain/formatted full rows |
| grid.rs | grid.go, format.go | Primary/alternate grids, cursor/margins/origin, editing, scrolling, all five Otto patches, cursor formatter |
| perform.rs, parser.rs, screen.rs | parser.go | Streaming parser callbacks, source-supported controls/CSI/SGR/modes; unsupported default callbacks remain no-ops |
| screen.rs, term.rs | format.go | Exact contents/state/history/attributes/input-mode/snapshot byte formatting |
| unicode-width 0.2.2 tables.rs | width_generated.go | Generated per-character Unicode17 widths; independent exhaustive Rust-oracle comparison |

`github.com/charmbracelet/x/ansi` v0.11.9 is the coordinator-verified stable
streaming DEC tokenizer only. Its emulator, grapheme widths, renderers and
terminal-history behavior are not used. Source C1/invalid-character filtering
and CSI parameter canonicalization are applied at the Go semantic callbacks.

Snapshot capture copies mutable visible rows and shares immutable history;
height growth clones history before mutating it. Formatting has no live parser
references. Cells preserve the source's 22-byte payload and byte-sized color/
attribute representation. Full-frame formatters are ported; unused vt100 APIs
such as arbitrary screen diffs and contents-between slices are not exposed or
claimed implemented.

The oracle is a standalone Cargo workspace whose only emulator dependency is
the pinned read-only vendored crate. Its outputs contain source plain rows,
wrap flags, cursor, history row/cell accounting and exact escape-byte hex for
contents, state, history, attributes, modes and Otto's composed snapshot.
56 synthetic cases cover terminal control/editing/color/modes, UTF8 splitting,
wide/combining text and every source PTY history/reflow regression.

`tooling/generate_width.py` independently translates the pinned dependency's
compressed width lookup tables into non-default ranges; LICENSE-UNICODE-WIDTH
retains the dependency's MIT license. A Python comparison confirmed generated
width values equal the separately compiled Rust oracle for every 1,114,112 code
point, including source control/default and invalid-scalar treatment. Go's test
also compares RuneWidth exhaustively rather than trusting a newer width library.

The coordinator observed Go test compilation RED (undefined New/RuneWidth)
after building the Rust oracle and generating fixture inputs. It then observed
full Go race/oracle GREEN in 1.556 seconds, including all 56 exact source
fixtures and all 1,114,112 width code points. Local PTY mirror integration is
implemented and awaits its own atomicity/race verification. Detached holder
behavior remains pending. See PLAN.md for integration gates.
