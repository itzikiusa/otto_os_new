# Capped working diff source leaf

Pinned source `crates/otto-git/src/working_diff.rs` defines one method, two
annotated tests (9+3 assertion sites) and a fixture helper with one success
assertion site. A fixture helper is not a third test case. Existing Go
`fixtureGit` retains that success guard with HardenedStdCommand/TestHermetic.

Approved public method is `(*LocalGit).WorkingDiffWithUntrackedCapped(ctx,
max int) (string, bool, error)`; max is UTF8 display bytes. Eval caller uses
200*1024. Source max clamps to 128MiB and zero returns empty/truncated without
checking a repo or spawning. Negative int has no Rust usize representation;
follow the existing Go capped-diff API's Invalid rejection for that domain.

Use existing LocalRead capture ownership, hardened command builder, deadlines,
kill/reap and raw diff arguments. Do not delegate to ReviewDiffText (that adds
omission markers and different file caps) or ordinary WorkingDiffText (which
omits staged/untracked changes).

1. Probe HEAD^{commit} with exact end-of-options. Failed verification falls
   through to hash-object -t tree --stdin with empty stdin and no -w. Source
   computes the repository-format empty tree without writing objects/index.
2. Capture raw-format diff --end-of-options <HEAD-or-empty-tree> -- at max.
   An ordinary nonzero diff failure remains the existing classified source
   Git error. If tracked output cuts, do not enumerate untracked names.
3. LocalRead ls-files -z --others --exclude-standard at64KiB; include complete
   NUL records only. The names-cut flag survives even when remaining names are
   processed. Stop/truncate on the129th record, incomplete final record or
   exhausted aggregate max. Invalid UTF8 filenames mark cut and are skipped;
   they still count toward the128-record ceiling.
4. Capture each raw-format diff --no-index -- /dev/null <literal filename> at
   remaining+1, with GIT_LITERAL_PATHSPECS=1. Exit1 is valid diff; any other
   nonzero is source Upstream(stderr), not silent empty evidence. Append at
   most remaining bytes and mark cut if a sentinel byte exceeded the budget.
5. Decode with existing Rust-compatible lossyUTF8. Expansion at a partial UTF8
   boundary is trimmed back to a valid boundary within max and marks cut.

Source original fixture preserves byte-identical index and staged patch before
and after ordinary/capped previews, ignores ignored files, includes newest
tracked content and untracked names with spaces, bounds huge multibyte patches,
and handles unborn HEAD without creating index. Tests use only private t.TempDir
repos, root explicitly runs actual Git. Worker executes no Git/client/provider.

Actual root private Git race gate exited0 in1.512s:
`reports/local/git-working-diff-actual-private-source-green.log`. Three groups
passed: the two original annotated source cases and the added zero-cap control.
The exact tested overlay implementation and unchanged tests were promoted to
normal graph; the source mapping/hashes are in
`testdata/working_diff_source.json`. Source tests are root-opt-in via
`OTTO_TEST_WORKING_DIFF_GIT=1`; no Git was executed by this worker.

This is the working-diff leaf, not a ReviewDiffText substitution or an evaluator
completion claim. Caller code owns the source truncation annotation. Every
actual subprocess retains existing hardened LocalRead capture and Close joins.
