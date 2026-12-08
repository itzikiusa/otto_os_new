# AWS CLI discovery and installer

Source: `crates/otto-aws/src/install.rs`, discovery/version/cache lines103–223,
job transitions lines226–286, install/pkg/process lines288–402, original tests
lines405–443. This leaf package does not import its parent AWS service.

`Paths` supplies owned data/home roots, environment and optional fixed binary/
Homebrew candidates. Nil environment uses the current process environment; nil
candidate lists use the two source absolute candidates. Explicit empty slices
suppress those host candidates, and empty Home means no home directory. Host
composition supplies its already resolved owned/user home explicitly.

`Locate` retains authoritative nonblank UTF-8 `OTTO_AWS_BIN`, first regular file
on PATH (without checking executable permission), fixed binaries, home-local,
data-bin and home aws-cli ordering. Invalid Unicode override behaves as absent,
matching Rust env::var. A present empty PATH searches the current directory.
`ResolveProgram` is exported for the parent CLI runner: bare command execution
uses the supplied PATH, skips nonexecutables, preserves permission failure, and
keeps a relative cwd result explicitly relative so Go cannot consult host PATH.

`Version` executes `--version` with empty AWS_PAGER, null stdin, a ten-second
limit, separate lossy UTF-8 stdout/stderr then concatenation, and ignores numeric
exit status when parsing succeeds. The first exact aws-cli/ token wins, including
an empty suffix. `VersionCache` is one last successful path/mtime entry, with no
negative cache and no singleflight behavior. `Installer.Status` combines presence,
version and a job snapshot; the parent HTTP layer adds real CLI counters.

`NewInstaller` requires a data directory and event bus. Its lifetime context owns
all children; Start reserves one running job atomically, independently of an HTTP
request context. Start/Snapshot return independent timestamp/error pointers.
Running and terminal transitions publish actual AwsInstallUpdated events. Jobs
have source JSON keys, omitted absent timestamps/errors and a valid UTF-8 log tail
of at most 4096 bytes. Repeated running starts do not publish another transition;
Close stops admission, cancels and joins its own task. Those explicit ownership
methods replace source OnceLock/runtime ownership without using a global fixture.

Already present binaries complete without execution. Otherwise actual argv uses
Homebrew install awscli, with source no-auto-update/noninteractive environment.
Homebrew failure propagates without pkg fallback. Only absent Homebrew selects
the official pkg URL through curl and installer -target CurrentUserHomeDirectory.
The sequential aws/aws_completer symlinks and downloaded-file removal preserve
source partial writes. Final discovery and a successful parsed version are required
for a fresh install. The production invocation has the source Homebrew behavior;
this package does not claim filesystem sandboxing of Homebrew itself.

Output is collected after process completion, despite the source streaming comment.
Normal completion drains stdout/stderr to EOF; cancellation kills only the direct
child and closes readers, matching Tokio output cancellation rather than keeping
Go pipe-copy goroutines blocked on inherited descendant descriptors. There is no
new process-group policy or arbitrary output drain deadline. Timeouts default to
source 20 minutes; a shorter injected StepTimeout is for private fixtures.

Verification: tests first failed on missing APIs. Subsequent meaningful regressions
caught bare-command host PATH lookup, executable search versus discovery ordering,
retained canceled output pipes and invalid UTF-8 override handling, and Go Remove incorrectly deleting a directory
where Rust remove_file refuses it. All subprocess
fixtures live in private temp directories; the tests never invoke actual AWS,
Homebrew, curl, pkg installer, network downloads or an existing profile. Original
version/idle DTO/log-cap assertions are retained alongside actual argv, environment,
version cache, events, successful brew/pkg, partial writes, failure and lifecycle
coverage. Final command/result is recorded below after verification. Real native
installation is owned by the coordinator and has not been performed here.

Final scoped verification: `GOMAXPROCS=2 dev/go test -p 2 -race
./internal/aws/install` exited 0, `ok otto/internal/aws/install 2.975s`.
The source directory-preservation regression first failed with `directory
unexpectedly replaced: <nil>`; the production unlink now uses the Unix file-only
unlink primitive atomically, preserving existing directories even during races.
This is package verification, not a claim that daemon integration or actual native
installation has been exercised.
