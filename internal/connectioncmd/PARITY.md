# Connection command builders parity

Source: complete `crates/otto-connections/src/builders.rs`, plus password
encoding in `otto-core/src/connection_credentials.rs`. All protocol builders and
save-time validation are implemented here as pure command plans. Shell parsing
and quoting match source shell-words 1.1.1; translated state transitions retain
its MIT notice in `LICENSE-shell-words`.

`BuildCommand(conn, secret, TerminalOptions)` returns the SSH plan CommandSpec,
warn_argv and an error. `Validate(kind, params, hasSecret)` is the source
create/update validator: it deliberately supplies placeholder credential x,
ignores hasSecret, then checks a non-null nested SSH config. This allows imported
profiles to be saved before a password exists while open-time plans still reject
unresolved secret placeholders. HTTP callers must install this validator.

SSH planning delegates to sshplan, preserving user config/keepalive behavior and
external identity paths. All kinds fall back to the caller-supplied login shell
when their required host/template/URI is absent, empty or non-string. CLI argv
order, numeric/string port acceptance, PostgreSQL db/database precedence and
MySQL's --database= protection match source. Local MySQL/Redis/Postgres use
MYSQL_PWD/REDISCLI_AUTH/PGPASSWORD. ClickHouse passwords remain argv values with
warn=true. MongoDB percent-encodes substituted UTF-8 password bytes, keeps its
single URI argument and does not enable that warning, matching source.

MySQL/Redis/Postgres/ClickHouse jump wrappers use source ssh -t options, optional
identity, jump, --, and shell-quoted remote words. Local environment is dropped;
MySQL adds -p only when a stored credential exists so the remote client prompts.
MongoDB/custom intentionally do not use that wrapper, even with a jump field.

Custom placeholder replacement iterates keys in source sorted order, handles
only string/number/bool values and skips command_template. Replacement can
cascade into later keys. Integers retain signed/unsigned 64-bit precision;
float display follows serde_json 1.0.151's zmij policy (fixed exponent -5..15,
.0 for integer-valued floats, signed/unpadded scientific exponents). Commands
are parsed into argv without a shell or variable expansion. The source's ASCII
space/tab/newline delimiters, comments at word boundaries, quoted empties,
backslash/newline handling, literal carriage/nonbreaking spaces, and missing
closing quote error are covered by fixtures.

Tests map every original builder regression: full/minimal SSH via the shared
plan suite; every protocol's configured and missing-input paths; local password
channels; Mongo secret substitution/deferred secret/error; imported option-like
values; ClickHouse warning behavior; custom templates/quoting/empty/error;
MySQL jump exact argv/prompt and no-secret behavior; remote shell quoting; Redis
jump without identity; nested-tunnel create-time validation. All tests are pure
fixtures and run no process, real database, host command or credential read.
Coordinator observed undefined BuildCommand/Validate/splitWords RED before
implementation. Green/race verification is coordinator-owned and pending.
Runtime process spawning, authorization and live-client connectivity remain
separate modules; these plans are not reported as working network engines.
