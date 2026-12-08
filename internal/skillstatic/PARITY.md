# Static skill reviewer

`Review(dir string) skillmodel.SkillStaticReport` ports the deterministic reviewer
included by `crates/otto-server/src/skill_review.rs` from
`skill_review_static.rs`, pinned source
`1f2ef5417569cd885d4768c34f10deca770c4b6d`. It returns source findings for missing
or unreadable `SKILL.md`; it has no process, network, secret, provider, repository
write, or background owner. Filesystem reads remain synchronous and best effort,
as in this source leaf. Review orchestration owns staging/off-runtime decisions.

The ten score areas, exact finding wording, stable severity/code ordering,
float32 average rounding, blocker list and verdict thresholds are retained. The
frontmatter scanner deliberately remains the source's first-value, line-based
scanner; it is not a general YAML validator. Description and name limits are
UTF-8 byte lengths, while the activation prefix and policy proximity window
count Unicode characters. The whole-word heuristic uses ASCII boundaries;
word-count splitting uses Unicode alphanumeric properties.

The reviewer reads regular script files without executing them. Recursive
example/reference counts omit dot names, whereas script enumeration includes
them. Directory symlinks encountered during recursion are skipped. Explicit
citations retain Unix `PathBuf::push` spelling (including `..` and symlink
resolution by the OS); they are not confined or cleaned. Home expansion is the
source `~`/`~/` rule, rejects `~other`, and does not invoke a shell. API route
fragments, placeholders and fenced paths have the exact source exclusions.
There is no added traversal cap, file-size cap, path restriction or severity
upgrade.

`source-cases.json` retains all fourteen source test groups and the literal
expressions of their 27 assertion macros. Five source bundled fixture packages
(13 files) are copied byte-for-byte under `testdata`, each with source path and
SHA-256. These are input fixtures, not agent instructions or executable tests.
The file/line mappings identify Go counterparts; counts do not independently
certify all heuristic or Unicode behavior. Additional private regressions cover
raw path/symlink spelling, lossy UTF-8 reads, strict eval JSON, dotfile asymmetry,
frontmatter duplicates, character versus byte limits, and collector thresholds.

Verification: initial API gate observed `undefined: Review` using the off-graph
pending tests and `/tmp/otto-skillstatic-red-overlay.json`; full output is
`/tmp/otto-skillstatic-missing-api-red.log`. Shared `skillmodel` is separately
owned and was published coherently before this gate. Full private focused race
`GOMAXPROCS=2 dev/go test -p 2 -race ./internal/skillstatic` passed in 2.004 s;
`/tmp/otto-skillstatic-first-race.log` retains the actual output. All fourteen
original groups, five additional semantic groups, and the fixture/ledger
integrity check ran. The bounded cache wrapper preserved its two known unknown
scratch entries; this port did not modify, delete, or bypass them. No broader
package, provider, native or application gate was run for this milestone.

This is only the static reviewer. It does not claim Skill Review agents,
review summarization, Eval/Golden/Matrix persistence, HTTP admission, daemon
composition, UI behavior or whole-family parity.
