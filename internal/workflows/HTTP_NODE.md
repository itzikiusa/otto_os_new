# Actual HTTP node checkpoint

http_request executes real guarded HTTP requests through the existing netguard.
It is distinct from source api_run, which delegates the saved API-client engine.
There are now nine implemented core kinds and seventeen explicitly unsupported
kinds. No new generic node executor, proxy daemon, or API-client reimplementation
was introduced. The immutable source assertion inventory remains pending mapping.

Source workflow_engine/nodes/http_request.rs defines uppercase/default GET and
invalid method fallback, required URL, preflight plus pinned connect/redirect guard,
30-second client deadline, optional nonnull JSON body, every HTTP status as normal
output, response-text read failure as empty string and JSON-or-text output.
Source Cargo.toml disables reqwest default features; no charset or compression
feature is selected. Installed exact reqwest0.13.5 response.rs163–174 delegates
String::from_utf8_lossy without charset. Shared transcript.LossyUTF8 is reused;
Go automatic compression is disabled and source default Accept is */*.

ServiceOptions.HTTPGuard is trusted host network plumbing, cloned on construction.
Nil selects the actual production guard. There is no request-level allow-local
option. Each node creates/owns a guarded client, closes its response and idle
connections, and ties work to the owned driver context. Source response collection
has no byte cap: this port preserves it, with no silent truncation or new size
error. Thirty seconds bounds client lifetime, not memory consumption; do not claim
a hard response-memory ceiling.

Four focused private-peer tests verify real POST JSON/status422, method fallback,
nonnull versus null body, invalid UTF8 with ignored charset, partial response-read
fallback, private redirect stop/no second dial, DNS rebinding refusal and actual
Service.Close cancel/join of an in-flight peer. Source guarded_redirect_policy
stops a blocked literal hop and returns the original302; the test initially
expected an error and was corrected against source lib.rs350–360. The shared
production guard behavior was unchanged.

Fixture peers bind private allocated loopback ports; an actual netguard resolves
an injected public address and maps only its numeric dial to that owned peer.
This is not an allow-all production adapter. A central unitServiceOptions helper
uses the actual guard with a refusing resolver for all unconfigured hostname
requests; explicit peer tests supply their own actual guard. Default production
literal-private refusal is separately exercised without DNS.

The first full gate exposed an old unsupported-node fixture still using
http_request to example.invalid. With the real node enabled it attempted DNS,
which failed before HTTP connection. The failed log is retained as
http-node-initial-red.jsonl. That one fixture now uses still-unsupported api_run
with a private unused loopback URL, keeping the unsupported-error assertion.
The corresponding mounted fixture was also switched to api_run. No live remote
HTTP request, provider CLI, Git command or user profile was used.

Retained final leaf race: workflows17.056s, workflowhttp7.891s,
providerresolve1.482s, 118 passing events. Final mounted/helper daemon gate:
3.284s, 14 passing events. Exact commands, source/current hashes and skips are in
testdata/http-node-coverage.json. Native Git remains coordinator-only opt-in.

The additive transaction_host.go API is separately tested: InsertRun delegates
existing insertion within a host transaction; CancelInTransaction reuses the one
existing cancellation CAS; Store.AnnounceCancel scopes a postcommit wakeup to the
selected database. Rollback exposes no inserted/canceled row, no transaction helper
publishes before commit, and another database receives no wakeup. RequestCancel
and its runtime admission behavior remain the existing authority.

api_run next requires the same concrete API-client executor used by daemon HTTP,
actual run acting-user/editor authority, source DTO normalization and engine
history/secret binding. Git PR and prepare_context require their real agent/Issue/
Git hosts; they remain unsupported until those dependencies actually execute.
